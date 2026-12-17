package main

import (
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

