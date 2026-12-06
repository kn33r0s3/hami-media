package hami

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestIssueTokenMatchesHamiWireFormat(t *testing.T) {
	key := []byte(strings.Repeat("k", 32))
	client, err := NewClient(Config{BaseURL: "http://localhost:8080", HMACKey: key})
	if err != nil {
		t.Fatal(err)
	}
	token, err := client.IssueToken("room-a", "publisher-a", RolePublish, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		t.Fatalf("token has %d parts, want 2", len(parts))
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(parts[0]))
	signature, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode signature: %v", err)
	}
	if !hmac.Equal(signature, mac.Sum(nil)) {
		t.Fatal("token signature is not compatible with Hami HMAC-SHA256")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	var claims tokenClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		t.Fatalf("decode claims: %v", err)
	}
	if claims.Room != "room-a" || claims.Subject != "publisher-a" {
		t.Fatalf("claims = %+v, want room-a/publisher-a", claims)
	}
	if len(claims.Roles) != 2 || claims.Roles[0] != "publish" || claims.Roles[1] != "subscribe" {
		t.Fatalf("publisher roles = %v, want publish+subscribe", claims.Roles)
	}
	if claims.Exp <= time.Now().Unix() || claims.Exp-claims.Iat > int64(time.Hour.Seconds()) {
		t.Fatalf("invalid token lifetime: iat=%d exp=%d", claims.Iat, claims.Exp)
	}
}

func TestNewClientTrimsHMACKeyFileWhitespace(t *testing.T) {
	key := []byte(strings.Repeat("k", 32))
	client, err := NewClient(Config{BaseURL: "http://localhost:8080", HMACKey: append(key, '\n')})
	if err != nil {
		t.Fatal(err)
	}
	token, err := client.IssueToken("room-a", "viewer-a", RoleSubscribe, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(token, ".")
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(parts[0]))
	signature, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	if !hmac.Equal(signature, mac.Sum(nil)) {
		t.Fatal("SDK did not normalize HMAC key whitespace like the server")
	}
}

func TestIssueTokenAddsBoundedTURNRESTCredentials(t *testing.T) {
	turnSecret := strings.Repeat("turn-secret-", 4)
	client, err := NewClient(Config{
		BaseURL:        "https://media.example.test",
		HMACKey:        []byte(strings.Repeat("k", 32)),
		TURNURL:        "turn:relay.example.test:3478",
		TURNRESTSecret: turnSecret,
	})
	if err != nil {
		t.Fatal(err)
	}
	token, err := client.IssueToken("room-a", "viewer-1", RoleSubscribe, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(token, ".")
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatal(err)
	}
	var claims tokenClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		t.Fatal(err)
	}
	if claims.TURNURL != "turn:relay.example.test:3478" || !strings.HasSuffix(claims.TURNUsername, ":viewer-1") {
		t.Fatalf("TURN claims = %+v", claims)
	}
	usernameExpiry, _, ok := strings.Cut(claims.TURNUsername, ":")
	if !ok || usernameExpiry != fmt.Sprint(claims.Exp) {
		t.Fatalf("TURN username expiry = %q, token expiry = %d", usernameExpiry, claims.Exp)
	}
	if claims.Exp <= claims.Iat || claims.Exp-claims.Iat > 600 {
		t.Fatalf("TURN token lifetime = %d seconds, want at most 600", claims.Exp-claims.Iat)
	}
	mac := hmac.New(sha1.New, []byte(turnSecret))
	_, _ = mac.Write([]byte(claims.TURNUsername))
	if got, want := claims.TURNCredential, base64.StdEncoding.EncodeToString(mac.Sum(nil)); got != want {
		t.Fatalf("TURN credential = %q, want %q", got, want)
	}
	if _, err := client.IssueToken("room-a", "viewer:1", RoleSubscribe, time.Minute); err == nil {
		t.Fatal("TURN REST accepted a subject containing ':'")
	}
}

func TestIssueTokenRejectsInvalidInputs(t *testing.T) {
	client, err := NewClient(Config{BaseURL: "https://hami.example", HMACKey: []byte(strings.Repeat("k", 32))})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		room    string
		subject string
		role    Role
		ttl     time.Duration
	}{
		{name: "empty room", subject: "user", role: RoleSubscribe, ttl: time.Minute},
		{name: "empty subject", room: "room", role: RoleSubscribe, ttl: time.Minute},
		{name: "unknown role", room: "room", subject: "user", role: "admin", ttl: time.Minute},
		{name: "short ttl", room: "room", subject: "user", role: RoleSubscribe, ttl: time.Millisecond},
		{name: "long ttl", room: "room", subject: "user", role: RoleSubscribe, ttl: 25 * time.Hour},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := client.IssueToken(tt.room, tt.subject, tt.role, tt.ttl); err == nil {
				t.Fatal("IssueToken succeeded for invalid input")
			}
		})
	}
}

func TestClientCallsAuthenticatedRoomAndReadEndpoints(t *testing.T) {
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			if got := r.Header.Get("Authorization"); got != "Bearer admin-secret" {
				t.Errorf("Authorization = %q", got)
			}
		}
		calls = append(calls, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "POST /admin/rooms":
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"room":"room-a","participants":0}`)
		case "GET /admin/rooms":
			fmt.Fprint(w, `{"rooms":["room-a"]}`)
		case "DELETE /admin/rooms/room-a":
			fmt.Fprint(w, `{"deleted":"room-a"}`)
		case "GET /health":
			fmt.Fprint(w, `{"status":"ready"}`)
		case "GET /stats":
			fmt.Fprint(w, `{"active_rooms":1,"publishers":2,"subscribers":3}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client, err := NewClient(Config{BaseURL: server.URL, AdminKey: "admin-secret"})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	room, err := client.CreateRoom(ctx, "room-a", "H264")
	if err != nil || room.Name != "room-a" {
		t.Fatalf("CreateRoom = %+v, %v", room, err)
	}
	rooms, err := client.ListRooms(ctx)
	if err != nil || len(rooms) != 1 || rooms[0] != "room-a" {
		t.Fatalf("ListRooms = %v, %v", rooms, err)
	}
	if err := client.DeleteRoom(ctx, "room-a"); err != nil {
		t.Fatal(err)
	}
	if err := client.Health(ctx); err != nil {
		t.Fatal(err)
	}
	stats, err := client.Stats(ctx)
	if err != nil || stats.ActiveRooms != 1 || stats.Subscribers != 3 {
		t.Fatalf("Stats = %+v, %v", stats, err)
	}
	want := []string{"POST /admin/rooms", "GET /admin/rooms", "DELETE /admin/rooms/room-a", "GET /health", "GET /stats"}
	if fmt.Sprint(calls) != fmt.Sprint(want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
}

func TestClientReturnsTypedHTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":"admin authorization required"}`)
	}))
	defer server.Close()
	client, err := NewClient(Config{BaseURL: server.URL, AdminKey: "wrong"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.ListRooms(context.Background())
	var apiError *HTTPError
	if !errors.As(err, &apiError) {
		t.Fatalf("error = %T %v, want *HTTPError", err, err)
	}
	if apiError.StatusCode != http.StatusUnauthorized || apiError.Message != "admin authorization required" {
		t.Fatalf("HTTPError = %+v", apiError)
	}
}

func TestClientAppliesRequestTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(100 * time.Millisecond)
		fmt.Fprint(w, `{"status":"ready"}`)
	}))
	defer server.Close()
	client, err := NewClient(Config{BaseURL: server.URL, RequestTimeout: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Health(context.Background()); err == nil {
		t.Fatal("Health succeeded after the configured request timeout")
	}
}

func TestNewClientRejectsUnsafeBaseURLs(t *testing.T) {
	for _, baseURL := range []string{"", "/relative", "ftp://hami.example", "https://user:pass@hami.invalid", "https://hami.example?token=secret"} {
		t.Run(baseURL, func(t *testing.T) {
			if _, err := NewClient(Config{BaseURL: baseURL}); err == nil {
				t.Fatalf("NewClient accepted %q", baseURL)
			}
		})
	}
}
