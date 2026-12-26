package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSSEBrokerEvictsOverflowedClientForChatReplay(t *testing.T) {
	state := newServeState()
	room := "chat-replay-room"
	state.openRoom(room)
	broker := state.broker(room)
	if broker == nil {
		t.Fatal("room SSE broker was not created")
	}

	slowClient := broker.subscribe()
	if got, want := cap(slowClient), 64; got != want {
		t.Fatalf("SSE client queue capacity = %d, want %d", got, want)
	}

	// Simulate a slow browser whose writer has stopped draining events.
	for i := 0; i < cap(slowClient); i++ {
		broker.publish(sseEvent{Type: "publisher-joined", Data: i})
	}
	if got := len(slowClient); got != cap(slowClient) {
		t.Fatalf("SSE queue fill = %d, want %d", got, cap(slowClient))
	}

	message := serveChatMessage{
		ID:   "chat-after-overflow",
		From: "viewer",
		Text: "this exact message must be replayed",
		At:   time.Now().UTC(),
	}
	state.addChat(room, message)

	if _, exists := broker.clients[slowClient]; exists {
		t.Fatal("overflowed SSE client remained registered")
	}

	// Existing buffered events may be drained, but the closed channel tells
	// serveSSE to return and makes the browser reconnect for history replay.
	for i := 0; i < cap(slowClient); i++ {
		if _, ok := <-slowClient; !ok {
			t.Fatalf("SSE channel closed before buffered event %d was drained", i)
		}
	}
	if _, ok := <-slowClient; ok {
		t.Fatal("overflowed SSE channel remained open after its queue drained")
	}

	// serveSSE sends state.recentChat(room) on every new subscription.
	// Verify that the exact message remains available to the replacement
	// connection, then ensure deferred unsubscribe after eviction is safe.
	replay := state.recentChat(room)
	if len(replay) != 1 {
		t.Fatalf("recent chat history length = %d, want 1", len(replay))
	}
	if replay[0].ID != message.ID || replay[0].Text != message.Text || replay[0].From != message.From {
		t.Fatalf("replayed chat = %#v, want exact message %#v", replay[0], message)
	}
	broker.unsubscribe(slowClient) // idempotent after overflow eviction

	reconnected := broker.subscribe()
	defer broker.unsubscribe(reconnected)
	broker.publish(sseEvent{Type: "publisher-joined", Data: "reconnected"})
	select {
	case event, ok := <-reconnected:
		if !ok || event.Type != "publisher-joined" {
			t.Fatalf("reconnected SSE event = %#v, open=%v", event, ok)
		}
	case <-time.After(time.Second):
		t.Fatal("replacement SSE client did not receive new room events")
	}
}

func TestSSEChatHistoryAndLiveSubscriptionAreGapless(t *testing.T) {
	const room = "atomic-chat-replay-room"
	const messageCount = 30
	const subscriberCount = 8

	state := newServeState()
	state.openRoom(room)
	start := make(chan struct{})
	writerDone := make(chan struct{})
	go func() {
		<-start
		for i := 0; i < messageCount; i++ {
			state.addChat(room, serveChatMessage{
				ID:   fmt.Sprintf("message-%02d", i),
				From: "publisher",
				Text: fmt.Sprintf("message body %02d", i),
				At:   time.Now().UTC(),
			})
		}
		close(writerDone)
	}()

	type subscriptionResult struct {
		counts map[string]int
		err    string
	}
	results := make(chan subscriptionResult, subscriberCount)
	var subscribers sync.WaitGroup
	for i := 0; i < subscriberCount; i++ {
		subscribers.Add(1)
		go func() {
			defer subscribers.Done()
			<-start
			broker, events, replay, ok := state.subscribeRoomWithChat(room)
			if !ok {
				results <- subscriptionResult{err: "room subscription was rejected"}
				return
			}
			defer broker.unsubscribe(events)

			counts := make(map[string]int, messageCount)
			for _, message := range replay {
				counts[message.ID]++
			}
			<-writerDone
			for {
				select {
				case event, open := <-events:
					if !open {
						results <- subscriptionResult{err: "live event stream closed before replay completed"}
						return
					}
					if event.Type != "chat" {
						continue
					}
					message, valid := event.Data.(serveChatMessage)
					if !valid {
						results <- subscriptionResult{err: "live chat event had an unexpected payload type"}
						return
					}
					counts[message.ID]++
				default:
					results <- subscriptionResult{counts: counts}
					return
				}
			}
		}()
	}
	close(start)
	subscribers.Wait()
	close(results)

	for result := range results {
		if result.err != "" {
			t.Fatal(result.err)
		}
		if len(result.counts) != messageCount {
			t.Fatalf("replay/live message IDs = %d, want %d", len(result.counts), messageCount)
		}
		for i := 0; i < messageCount; i++ {
			id := fmt.Sprintf("message-%02d", i)
			if got := result.counts[id]; got != 1 {
				t.Fatalf("message %q was delivered %d times across replay and live queue, want exactly once", id, got)
			}
		}
	}
}

func TestServeChatBoundsReplayMetadataFields(t *testing.T) {
	server, verifier, _ := newBrowserServeTestServer(t, strings.Repeat("k", 32))
	state := newServeState()
	token, err := mintBrowserSFUTokenForRoom(
		verifier, verifier.room, "viewer-1", sfuTokenRoleSubscribe, time.Minute,
	)
	if err != nil {
		t.Fatalf("mint chat token: %v", err)
	}

	request := func(id, from string) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(map[string]string{
			"token": token,
			"id":    id,
			"from":  from,
			"text":  "hello",
		})
		if err != nil {
			t.Fatalf("marshal chat request: %v", err)
		}
		req := httptest.NewRequest(http.MethodPost, "/rooms/"+verifier.room+"/chat", bytes.NewReader(body))
		req.RemoteAddr = "127.0.0.1:12345"
		rec := httptest.NewRecorder()
		serveHandleChat(rec, req, server, state, verifier.room)
		return rec
	}

	t.Run("sender label is bounded", func(t *testing.T) {
		rec := request("valid-id", strings.Repeat("x", maxServeChatDisplayBytes+1))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("oversized sender display status = %d, want %d: %s", rec.Code, http.StatusBadRequest, rec.Body.String())
		}
		if got := len(state.recentChat(verifier.room)); got != 0 {
			t.Fatalf("oversized sender wrote %d chat messages, want 0", got)
		}
	})

	t.Run("message id is bounded", func(t *testing.T) {
		rec := request(strings.Repeat("i", maxServeChatMessageIDBytes+1), "Alice")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("oversized message ID status = %d, want %d: %s", rec.Code, http.StatusBadRequest, rec.Body.String())
		}
		if got := len(state.recentChat(verifier.room)); got != 0 {
			t.Fatalf("oversized message ID wrote %d chat messages, want 0", got)
		}
	})

	t.Run("bounded display and id are retained", func(t *testing.T) {
		const display = "Alice"
		const id = "chat-message-001"
		rec := request(id, display)
		if rec.Code != http.StatusOK {
			t.Fatalf("bounded chat request status = %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
		}
		messages := state.recentChat(verifier.room)
		if len(messages) != 1 || messages[0].ID != id || messages[0].From != display {
			t.Fatalf("stored chat message = %#v, want id=%q from=%q", messages, id, display)
		}
	})
}

func TestServeChatRateLimitsEachAccountSeparately(t *testing.T) {
	server, verifier, _ := newBrowserServeTestServer(t, strings.Repeat("k", 32))
	state := newServeState()
	send := func(subject string) int {
		t.Helper()
		token, err := mintBrowserSFUTokenForRoom(
			verifier, verifier.room, subject, sfuTokenRoleSubscribe, time.Minute,
		)
		if err != nil {
			t.Fatalf("mint chat token: %v", err)
		}
		body, err := json.Marshal(map[string]string{
			"token": token, "text": "hello", "from": "Alice",
		})
		if err != nil {
			t.Fatalf("marshal chat request: %v", err)
		}
		req := httptest.NewRequest(http.MethodPost, "/rooms/"+verifier.room+"/chat", bytes.NewReader(body))
		req.RemoteAddr = "127.0.0.1:12345"
		rec := httptest.NewRecorder()
		serveHandleChat(rec, req, server, state, verifier.room)
		return rec.Code
	}
	for i := 0; i < 120; i++ {
		if code := send("flooder"); code != http.StatusOK {
			t.Fatalf("message %d status = %d, want %d", i+1, code, http.StatusOK)
		}
	}
	if code := send("flooder"); code != http.StatusTooManyRequests {
		t.Fatalf("over-limit account status = %d, want %d", code, http.StatusTooManyRequests)
	}
	// Another viewer behind the same NAT address must keep chatting.
	if code := send("neighbour"); code != http.StatusOK {
		t.Fatalf("other account on the same IP status = %d, want %d", code, http.StatusOK)
	}
}

func TestDecodeM7HJSONRejectsTrailingValues(t *testing.T) {
	for _, tc := range []struct {
		name    string
		body    string
		wantErr bool
	}{
		{name: "single object", body: `{"value":"ok"}`},
		{name: "single object with trailing whitespace", body: "{\"value\":\"ok\"} \n\t"},
		{name: "second JSON object", body: `{"value":"ok"} {"value":"second"}`, wantErr: true},
		{name: "trailing garbage", body: `{"value":"ok"} trailing`, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
			recorder := httptest.NewRecorder()
			var decoded struct {
				Value string `json:"value"`
			}
			err := decodeM7HJSON(recorder, request, &decoded)
			if (err != nil) != tc.wantErr {
				t.Fatalf("decodeM7HJSON() error = %v, wantErr %t", err, tc.wantErr)
			}
			if !tc.wantErr && decoded.Value != "ok" {
				t.Fatalf("decoded value = %q, want ok", decoded.Value)
			}
		})
	}
}
