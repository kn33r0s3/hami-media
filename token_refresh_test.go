package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestBrowserServeTokenRefreshReconnect(t *testing.T) {
	if os.Getenv("HAMI_RUN_BROWSER_TOKEN_REFRESH") != "1" {
		t.Skip("set HAMI_RUN_BROWSER_TOKEN_REFRESH=1 to run the real-browser token refresh proof")
	}
	chromePath := os.Getenv("HAMI_E2E_CHROME")
	if chromePath == "" {
		t.Fatal("HAMI_E2E_CHROME is required")
	}
	binaryPath := os.Getenv("HAMI_E2E_BINARY")
	if binaryPath == "" {
		t.Fatal("HAMI_E2E_BINARY is required")
	}
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Fatalf("find Node.js for browser E2E harness: %v", err)
	}

	const adminKey = "hami-token-refresh-admin-key-32-bytes"
	server, verifier, profile := newBrowserServeTestServer(t, adminKey)
	if _, err := server.rooms.createRoom("demo", "H264", profile); err != nil {
		t.Fatalf("create browser token refresh room: %v", err)
	}
	state := newServeState()
	state.openRoom(verifier.room)
	state.openRoom("demo")
	server.rooms.onRoomCreated = state.openRoom
	server.rooms.onRoomClosed = state.closeRoom

	httpServer := httptest.NewServer(corsMiddleware(
		newBrowserServeMux(server, state, verifier, true),
	))
	t.Cleanup(httpServer.Close)

	resultsPath := os.Getenv("HAMI_E2E_RESULTS")
	if resultsPath == "" {
		resultsPath = filepath.Join(t.TempDir(), "token-refresh-results.json")
	}
	command := exec.Command(nodePath, "test/browser_e2e.mjs")
	command.Dir = "."
	command.Env = append(os.Environ(),
		"HAMI_E2E_BINARY="+binaryPath,
		"HAMI_E2E_CHROME="+chromePath,
		"HAMI_E2E_SERVER_URL="+httpServer.URL,
		"HAMI_E2E_TOKEN_REFRESH_ONLY=1",
		"HAMI_E2E_RECONNECT_ONLY=0",
		"HAMI_E2E_NETWORK_IMPAIRMENT_ONLY=0",
		"HAMI_E2E_PRODUCTION_ONLY=0",
		"HAMI_E2E_RESULTS="+resultsPath,
	)
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	if err := command.Run(); err != nil {
		t.Fatalf("run real-browser token refresh harness: %v", err)
	}

	var result struct {
		T02TokenRefresh struct {
			Pass bool `json:"pass"`
		} `json:"T02TokenRefresh"`
	}
	file, err := os.Open(resultsPath)
	if err != nil {
		t.Fatalf("open browser token refresh result: %v", err)
	}
	defer file.Close()
	if err := json.NewDecoder(file).Decode(&result); err != nil {
		t.Fatalf("decode browser token refresh result: %v", err)
	}
	if !result.T02TokenRefresh.Pass {
		t.Fatal("browser token refresh result did not pass")
	}
}
