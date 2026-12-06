package main

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

func TestConfiguredMediaURLRequiresLoopbackOrigin(t *testing.T) {
	for _, raw := range []string{
		"https://media.example.com",
		"https://user:pass@127.0.0.1",
		"http://127.0.0.1/path",
		"http://127.0.0.1/?token=secret",
		"ftp://localhost:8080",
	} {
		t.Run(raw, func(t *testing.T) {
			if _, err := configuredMediaURL(raw); err == nil {
				t.Fatalf("configuredMediaURL accepted %q", raw)
			}
		})
	}
	for _, raw := range []string{"", "http://127.0.0.1:8080", "https://localhost:8443", "http://[::1]:8080"} {
		t.Run("accepted/"+raw, func(t *testing.T) {
			if _, err := configuredMediaURL(raw); err != nil {
				t.Fatalf("configuredMediaURL rejected %q: %v", raw, err)
			}
		})
	}
}

func TestConfiguredHMACKeyRequiresOneSourceAndValidLength(t *testing.T) {
	for _, name := range []string{"HAMI_SFU_HMAC_KEY", "HAMI_SFU_HMAC_KEY_FILE"} {
		value, exists := os.LookupEnv(name)
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			var err error
			if exists {
				err = os.Setenv(name, value)
			} else {
				err = os.Unsetenv(name)
			}
			if err != nil {
				t.Errorf("restore %s: %v", name, err)
			}
		})
	}
	if _, err := configuredHMACKey(); err == nil {
		t.Fatal("configuredHMACKey accepted missing key sources")
	}

	if err := os.Setenv("HAMI_SFU_HMAC_KEY_FILE", "/tmp/hami-key"); err != nil {
		t.Fatal(err)
	}
	if err := os.Setenv("HAMI_SFU_HMAC_KEY", strings.Repeat("x", 32)); err != nil {
		t.Fatal(err)
	}
	if _, err := configuredHMACKey(); err == nil {
		t.Fatal("configuredHMACKey accepted both key sources")
	}

	if err := os.Unsetenv("HAMI_SFU_HMAC_KEY_FILE"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HAMI_SFU_HMAC_KEY", strings.Repeat("x", 31))
	if _, err := configuredHMACKey(); err == nil {
		t.Fatal("configuredHMACKey accepted a short key")
	}

	t.Setenv("HAMI_SFU_HMAC_KEY", strings.Repeat("x", 32))
	key, err := configuredHMACKey()
	if err != nil || len(key) != 32 {
		t.Fatalf("configuredHMACKey returned %d bytes, %v", len(key), err)
	}
}

func TestBrowserLinkKeepsTokenInFragment(t *testing.T) {
	baseURL, err := url.Parse("http://127.0.0.1:8080")
	if err != nil {
		t.Fatal(err)
	}
	got, err := browserLink(baseURL, "/examples/streamer.html", "room-a",
		"streamer_id", "publisher-a", "signed.token")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Query().Get("room") != "room-a" ||
		parsed.Query().Get("streamer_id") != "publisher-a" ||
		parsed.Query().Has("token") ||
		parsed.Fragment != "token=signed.token" {
		t.Fatalf("browser link leaks token into request query or has wrong claims: %s", got)
	}
}

func TestDashboardIsLoopbackDemoWithNoStoreHeaders(t *testing.T) {
	page := template.Must(template.New("test").Parse(`<a href="{{.PublisherURL}}">publish</a>`))
	handler := dashboardHandler(page, dashboardData{
		PublisherURL: "http://127.0.0.1:8080/examples/streamer.html#token=secret",
	})
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
	if response.Code != http.StatusOK ||
		response.Header().Get("Cache-Control") != "no-store" ||
		response.Header().Get("Referrer-Policy") != "no-referrer" ||
		!strings.Contains(response.Body.String(), "token=secret") {
		t.Fatalf("dashboard response: status=%d headers=%v body=%s",
			response.Code, response.Header(), response.Body.String())
	}
	for _, request := range []*http.Request{
		httptest.NewRequest(http.MethodPost, "/", nil),
		httptest.NewRequest(http.MethodGet, "/other", nil),
		httptest.NewRequest(http.MethodGet, "/?token=secret", nil),
	} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusNotFound {
			t.Errorf("%s %s returned %d, want 404", request.Method, request.URL, response.Code)
		}
	}
}
