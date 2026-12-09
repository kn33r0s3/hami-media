package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestBrowserServeServerRestartRecovery(t *testing.T) {
	if os.Getenv("HAMI_RUN_BROWSER_SERVER_RESTART") != "1" {
		t.Skip("set HAMI_RUN_BROWSER_SERVER_RESTART=1 to run the real-browser server restart proof")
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

	resultsPath := filepath.Join(t.TempDir(), "server-restart-results.json")
	command := exec.Command(nodePath, "test/browser_e2e.mjs")
	command.Dir = "."
	command.Env = append(os.Environ(),
		"HAMI_E2E_BINARY="+binaryPath,
		"HAMI_E2E_CHROME="+chromePath,
		"HAMI_E2E_SERVER_RESTART_ONLY=1",
		"HAMI_E2E_RECONNECT_ONLY=0",
		"HAMI_E2E_TOKEN_REFRESH_ONLY=0",
		"HAMI_E2E_NETWORK_IMPAIRMENT_ONLY=0",
		"HAMI_E2E_PRODUCTION_ONLY=0",
		"HAMI_E2E_RESULTS="+resultsPath,
	)
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	if err := command.Run(); err != nil {
		t.Fatalf("run real-browser server restart harness: %v", err)
	}

	var result struct {
		T02ServerRestart struct {
			Pass bool `json:"pass"`
		} `json:"T02ServerRestart"`
	}
	file, err := os.Open(resultsPath)
	if err != nil {
		t.Fatalf("open browser server restart result: %v", err)
	}
	defer file.Close()
	if err := json.NewDecoder(file).Decode(&result); err != nil {
		t.Fatalf("decode browser server restart result: %v", err)
	}
	if !result.T02ServerRestart.Pass {
		t.Fatal("browser server restart result did not pass")
	}
}
