package main

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	hamisdk "github.com/kn33r0s3/hami-media/sdk/go/hami"
)

func TestGoSDKUsesActualRoomHandlersAndIssuesAcceptedTokens(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	rooms := newRoomManager()
	adminKey := "integration-admin-key-with-at-least-32-bytes"
	admin := newAdminServer(rooms, []byte(adminKey), nil, newResumeStore())
	verifier, err := newSFUAuthVerifier(key, "sdk-room")
	if err != nil {
		t.Fatal(err)
	}
	admin.auth = verifier
	server := httptest.NewServer(admin.roomManagementOnly())
	defer server.Close()

	client, err := hamisdk.NewClient(hamisdk.Config{
		BaseURL:        server.URL,
		AdminKey:       adminKey,
		HMACKey:        key,
		TURNURL:        "turn:relay.example.test:3478",
		TURNRESTSecret: "turn-rest-test-secret-with-at-least-32-bytes",
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := client.CreateRoom(ctx, "sdk-room", "H264"); err != nil {
		t.Fatalf("create room through actual admin handler: %v", err)
	}
	names, err := client.ListRooms(ctx)
	if err != nil || len(names) != 1 || names[0] != "sdk-room" {
		t.Fatalf("list rooms = %v, %v", names, err)
	}
	if err := client.DeleteRoom(ctx, "sdk-room"); err != nil {
		t.Fatalf("delete room through actual admin handler: %v", err)
	}

	token, err := client.IssueToken("sdk-room", "publisher-1", hamisdk.RolePublish, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := verifyBrowserSFUToken(verifier, token, sfuTokenRolePublish, "publisher-1"); err != nil {
		t.Fatalf("server rejected SDK publish token: %v", err)
	}
	if _, err := verifyBrowserSFUToken(verifier, token, sfuTokenRoleSubscribe, "publisher-1"); err != nil {
		t.Fatalf("server rejected SDK publish token's subscribe grant: %v", err)
	}
	if err := client.RevokeToken(ctx, token); err != nil {
		t.Fatalf("revoke token through actual admin handler: %v", err)
	}
	if _, err := verifyBrowserSFUToken(verifier, token, sfuTokenRoleSubscribe, "publisher-1"); !errors.Is(err, errSFUAuthRevoked) {
		t.Fatalf("revoked token verify error = %v, want token revoked", err)
	}
	if err := client.RevokeToken(ctx, token); err != nil {
		t.Fatalf("repeat token revocation should be idempotent: %v", err)
	}
}
