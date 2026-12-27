package main

import (
	"encoding/json"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"testing"
)

func TestBrowserTokenMintHandlerIssuesRoleScopedShortLivedToken(t *testing.T) {
	verifier := testSFUAuthVerifier(t)
	request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/browser-token", strings.NewReader(`{"role":"publish","subject":"streamer-1"}`))
	request.RemoteAddr = "127.0.0.1:54321"
	request.Header.Set("Origin", "http://127.0.0.1")
	response := httptest.NewRecorder()

	browserTokenMintHandler(verifier, true).ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
	}
	if got := response.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	var result struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode token response: %v", err)
	}
	claims, err := verifyBrowserSFUToken(verifier, result.Token, sfuTokenRolePublish, "streamer-1")
	if err != nil {
		t.Fatalf("verify minted publish token: %v", err)
	}
	if claims.Exp-claims.Iat > int64(browserTokenDefaultTTL.Seconds()) {
		t.Fatalf("token lifetime = %d seconds, exceeds %s", claims.Exp-claims.Iat, browserTokenDefaultTTL)
	}
	claims, err = verifyBrowserSFUToken(verifier, result.Token, sfuTokenRoleSubscribe, "streamer-1")
	if err != nil {
		t.Fatalf("verify minted publish token for room events: %v", err)
	}
	if len(claims.Roles) != 2 || claims.Roles[0] != sfuTokenRolePublish || claims.Roles[1] != sfuTokenRoleSubscribe {
		t.Fatalf("publisher token roles = %v, want publish and subscribe", claims.Roles)
	}
}

func TestBrowserTokenMintHandlerKeepsViewerTokenSubscribeOnly(t *testing.T) {
	verifier := testSFUAuthVerifier(t)
	request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/browser-token", strings.NewReader(`{"role":"subscribe","subject":"viewer-1"}`))
	request.RemoteAddr = "127.0.0.1:54321"
	request.Header.Set("Origin", "http://127.0.0.1")
	response := httptest.NewRecorder()

	browserTokenMintHandler(verifier, true).ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
	}
	var result struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode token response: %v", err)
	}
	claims, err := verifyBrowserSFUToken(verifier, result.Token, sfuTokenRoleSubscribe, "viewer-1")
	if err != nil {
		t.Fatalf("verify minted subscribe token: %v", err)
	}
	if len(claims.Roles) != 1 || claims.Roles[0] != sfuTokenRoleSubscribe {
		t.Fatalf("viewer token roles = %v, want subscribe only", claims.Roles)
	}
	if _, err := verifyBrowserSFUToken(verifier, result.Token, sfuTokenRolePublish, "viewer-1"); err == nil {
		t.Fatal("viewer token granted publish role")
	}
}

func TestBrowserTokenMintHandlerRequiresLoopbackSameOrigin(t *testing.T) {
	tests := []struct {
		name       string
		allow      bool
		target     string
		remoteAddr string
		origin     string
		wantStatus int
	}{
		{name: "non-loopback listener", allow: false, remoteAddr: "127.0.0.1:54321", origin: "http://127.0.0.1", wantStatus: http.StatusForbidden},
		{name: "non-loopback client", allow: true, remoteAddr: "192.0.2.10:54321", origin: "http://127.0.0.1", wantStatus: http.StatusForbidden},
		{name: "cross-origin browser", allow: true, remoteAddr: "127.0.0.1:54321", origin: "https://attacker.example", wantStatus: http.StatusForbidden},
		{name: "public origin through loopback proxy", allow: true, target: "https://media.example/browser-token", remoteAddr: "127.0.0.1:54321", origin: "https://media.example", wantStatus: http.StatusForbidden},
		{name: "missing origin", allow: true, remoteAddr: "127.0.0.1:54321", wantStatus: http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			target := tt.target
			if target == "" {
				target = "http://127.0.0.1/browser-token"
			}
			request := httptest.NewRequest(http.MethodPost, target, strings.NewReader(`{"role":"subscribe","subject":"viewer-1"}`))
			request.RemoteAddr = tt.remoteAddr
			if tt.origin != "" {
				request.Header.Set("Origin", tt.origin)
			}
			response := httptest.NewRecorder()

			browserTokenMintHandler(testSFUAuthVerifier(t), tt.allow).ServeHTTP(response, request)

			if response.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d: %s", response.Code, tt.wantStatus, response.Body.String())
			}
		})
	}
}

func TestBrowserTokenMintHandlerRejectsInvalidRequest(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		body       string
		wantStatus int
	}{
		{name: "method", method: http.MethodGet, body: `{}`, wantStatus: http.StatusMethodNotAllowed},
		{name: "missing subject", method: http.MethodPost, body: `{"role":"publish"}`, wantStatus: http.StatusBadRequest},
		{name: "invalid role", method: http.MethodPost, body: `{"role":"admin","subject":"streamer-1"}`, wantStatus: http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest(tt.method, "http://127.0.0.1/browser-token", strings.NewReader(tt.body))
			request.RemoteAddr = "127.0.0.1:54321"
			request.Header.Set("Origin", "http://127.0.0.1")
			response := httptest.NewRecorder()

			browserTokenMintHandler(testSFUAuthVerifier(t), true).ServeHTTP(response, request)

			if response.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d: %s", response.Code, tt.wantStatus, response.Body.String())
			}
		})
	}
}

func TestIsLoopbackListener(t *testing.T) {
	tests := []struct {
		name string
		addr net.Addr
		want bool
	}{
		{name: "IPv4 loopback", addr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}, want: true},
		{name: "IPv6 loopback", addr: &net.TCPAddr{IP: net.IPv6loopback}, want: true},
		{name: "wildcard", addr: &net.TCPAddr{IP: net.IPv4zero}, want: false},
		{name: "public", addr: &net.TCPAddr{IP: net.ParseIP("192.0.2.1")}, want: false},
		{name: "invalid", addr: &net.TCPAddr{IP: nil}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isLoopbackListener(tt.addr); got != tt.want {
				t.Fatalf("isLoopbackListener() = %t, want %t", got, tt.want)
			}
		})
	}

}

func TestBrowserServeStaticAssetsAreIndependentOfWorkingDirectory(t *testing.T) {
	t.Chdir(t.TempDir())

	mux := newBrowserServeMux(
		&m7hRemoteSFUServer{},
		newServeState(),
		testSFUAuthVerifier(t),
		false,
	)
	tests := []struct {
		path string
		want string
	}{
		{path: "/examples/streamer.html", want: "Hami Browser Streamer"},
		{path: "/examples/viewer.html", want: "Hami Browser Viewer"},
		{path: "/examples/direct-peer.html", want: "Hami Direct Peer Playground"},
		{path: "/examples/relay-tree.html", want: "Hami Peer Relay Tree"},
		{path: "/examples/browser-token.js", want: "requestBrowserToken"},
		{path: "/examples/browser-effects.js", want: "HamiBrowserEffects"},
		{path: "/sdk/web/hami.js", want: "HamiClient"},
		{path: "/sdk/web/livestate.js", want: "HamiLiveState"},
		{path: "/sdk/web/hami-direct.js", want: "HamiDirectPeer"},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "http://127.0.0.1"+tt.path, nil)
			response := httptest.NewRecorder()
			mux.ServeHTTP(response, request)

			if response.Code != http.StatusOK {
				t.Fatalf("GET %s status = %d, want %d", tt.path, response.Code, http.StatusOK)
			}
			if !strings.Contains(response.Body.String(), tt.want) {
				t.Fatalf("GET %s body does not contain %q", tt.path, tt.want)
			}
		})
	}
}

// The server's program contains the example pages and the browser SDK, and it
// answers requests for them without a token. Nothing else in those folders, such
// as an application's settings, database or packages, may get into it.
func TestServerProgramContainsOnlyPagesAndSDK(t *testing.T) {
	kinds := map[string]bool{".html": true, ".js": true, ".mjs": true, ".cjs": true, ".mts": true, ".ts": true, ".md": true}
	files := 0
	err := fs.WalkDir(browserAssets, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		files++
		if folder := path.Dir(name); (folder != "examples" && folder != "sdk/web") || !kinds[path.Ext(name)] {
			t.Errorf("the program contains %s", name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"examples/streamer.html", "examples/viewer.html", "sdk/web/hami.js", "sdk/web/index.mjs"} {
		if _, err := fs.Stat(browserAssets, name); err != nil {
			t.Errorf("a page or SDK file is missing: %v", err)
		}
	}
	if files < 10 {
		t.Errorf("only %d files", files)
	}
}
