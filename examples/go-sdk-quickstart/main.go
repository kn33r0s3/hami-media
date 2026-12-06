package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/kn33r0s3/hami-media/sdk/go/hami"
)

const (
	defaultMediaURL = "http://127.0.0.1:8080"
	tokenLifetime   = 10 * time.Minute
)

type dashboardData struct {
	Room         string
	PublisherURL string
	ViewerURL    string
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, output io.Writer) (returnErr error) {
	mediaURL, err := configuredMediaURL(os.Getenv("HAMI_URL"))
	if err != nil {
		return err
	}
	adminKey := os.Getenv("HAMI_ADMIN_KEY")
	if len([]byte(adminKey)) < 32 {
		return errors.New("HAMI_ADMIN_KEY must contain at least 32 bytes")
	}
	hmacKey, err := configuredHMACKey()
	if err != nil {
		return err
	}
	client, err := hami.NewClient(hami.Config{
		BaseURL:        mediaURL.String(),
		AdminKey:       adminKey,
		HMACKey:        hmacKey,
		TURNURL:        os.Getenv("HAMI_TURN_URL"),
		TURNRESTSecret: os.Getenv("HAMI_TURN_REST_SECRET"),
	})
	if err != nil {
		return fmt.Errorf("configure Hami Go client: %w", err)
	}
	if err := client.Health(ctx); err != nil {
		return fmt.Errorf("check Hami server: %w", err)
	}

	randomID := make([]byte, 8)
	if _, err := rand.Read(randomID); err != nil {
		return fmt.Errorf("create temporary room ID: %w", err)
	}
	room := "go-quickstart-" + hex.EncodeToString(randomID)
	if _, err := client.CreateRoom(ctx, room, "H264"); err != nil {
		return fmt.Errorf("create temporary room: %w", err)
	}
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := client.DeleteRoom(cleanupCtx, room); err != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("delete temporary room %q: %w", room, err))
		}
	}()

	publisherToken, err := client.IssueToken(room, "go-quickstart-publisher", hami.RolePublish, tokenLifetime)
	if err != nil {
		return fmt.Errorf("issue publisher token: %w", err)
	}
	viewerToken, err := client.IssueToken(room, "go-quickstart-viewer", hami.RoleSubscribe, tokenLifetime)
	if err != nil {
		return fmt.Errorf("issue viewer token: %w", err)
	}
	publisherURL, err := browserLink(mediaURL, "/examples/streamer.html", room,
		"streamer_id", "go-quickstart-publisher", publisherToken)
	if err != nil {
		return err
	}
	viewerURL, err := browserLink(mediaURL, "/examples/viewer.html", room,
		"viewer_id", "go-quickstart-viewer", viewerToken)
	if err != nil {
		return err
	}
	if err := serveDashboard(ctx, output, dashboardData{
		Room: room, PublisherURL: publisherURL, ViewerURL: viewerURL,
	}); err != nil {
		return err
	}
	return nil
}

func configuredMediaURL(raw string) (*url.URL, error) {
	if strings.TrimSpace(raw) == "" {
		raw = defaultMediaURL
	}
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" ||
		(parsed.Scheme != "http" && parsed.Scheme != "https") ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" ||
		(parsed.Path != "" && parsed.Path != "/") {
		return nil, errors.New("HAMI_URL must be an http(s) loopback origin without credentials, path, query, or fragment")
	}
	host := parsed.Hostname()
	ip := net.ParseIP(host)
	if !strings.EqualFold(host, "localhost") && (ip == nil || !ip.IsLoopback()) {
		return nil, errors.New("the Go quickstart is local-only; HAMI_URL must use localhost or a loopback IP")
	}
	parsed.Path = ""
	return parsed, nil
}

func configuredHMACKey() ([]byte, error) {
	keyFile, hasFile := os.LookupEnv("HAMI_SFU_HMAC_KEY_FILE")
	keyValue, hasValue := os.LookupEnv("HAMI_SFU_HMAC_KEY")
	if hasFile == hasValue {
		return nil, errors.New("set exactly one of HAMI_SFU_HMAC_KEY_FILE or HAMI_SFU_HMAC_KEY")
	}
	var key []byte
	if hasFile {
		if strings.TrimSpace(keyFile) == "" {
			return nil, errors.New("HAMI_SFU_HMAC_KEY_FILE cannot be empty")
		}
		var err error
		key, err = os.ReadFile(keyFile)
		if err != nil {
			return nil, fmt.Errorf("read Hami HMAC key file: %w", err)
		}
	} else {
		key = []byte(keyValue)
	}
	key = []byte(strings.TrimSpace(string(key)))
	if len(key) < 32 {
		return nil, errors.New("Hami HMAC key must contain at least 32 bytes")
	}
	return key, nil
}

func browserLink(baseURL *url.URL, path, room, identityParameter, identity, token string) (string, error) {
	if baseURL == nil || (identityParameter != "streamer_id" && identityParameter != "viewer_id") {
		return "", errors.New("invalid browser link configuration")
	}
	link := *baseURL
	link.Path = path
	query := url.Values{"room": {room}, identityParameter: {identity}}
	link.RawQuery = query.Encode()
	link.Fragment = url.Values{"token": {token}}.Encode()
	return link.String(), nil
}

func serveDashboard(ctx context.Context, output io.Writer, data dashboardData) error {
	page, err := template.New("quickstart").Parse(`<!doctype html>
<html lang="en"><meta charset="utf-8"><title>Hami Go SDK quickstart</title>
<h1>Hami Go SDK quickstart</h1>
<p>Temporary room: <code>{{.Room}}</code></p>
<p>Tokens expire in 10 minutes. Open the publisher first and allow camera/microphone access.</p>
<ul>
  <li><a href="{{.PublisherURL}}" rel="noopener noreferrer">Open camera publisher</a></li>
  <li><a href="{{.ViewerURL}}" rel="noopener noreferrer">Open viewer</a></li>
</ul>
<p>This dashboard listens on loopback only. Do not expose it to a network.</p>
</html>`)
	if err != nil {
		return fmt.Errorf("prepare local dashboard: %w", err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("listen for local dashboard: %w", err)
	}
	server := &http.Server{
		Handler:           dashboardHandler(page, data),
		ReadHeaderTimeout: 5 * time.Second,
	}
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- server.Serve(listener)
	}()
	fmt.Fprintf(output, "Go SDK dashboard: http://%s/\n", listener.Addr())
	fmt.Fprintf(output, "Temporary room %q will be deleted when this process exits.\n", data.Room)

	select {
	case err := <-serveDone:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("serve local dashboard: %w", err)
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			_ = server.Close()
			serveErr := <-serveDone
			return errors.Join(fmt.Errorf("shut down local dashboard: %w", err), serveErr)
		}
		if err := <-serveDone; !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("stop local dashboard: %w", err)
		}
		return nil
	}
}

func dashboardHandler(page *template.Template, data dashboardData) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/" || r.URL.RawQuery != "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; base-uri 'none'; frame-ancestors 'none'")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if err := page.Execute(w, data); err != nil {
			http.Error(w, "could not render quickstart dashboard", http.StatusInternalServerError)
			return
		}
	})
}
