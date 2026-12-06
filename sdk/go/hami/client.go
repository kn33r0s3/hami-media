// Package hami provides a Go backend client for Hami's browser-facing serve API.
package hami

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/pion/turn/v5"
)

const (
	defaultRequestTimeout = 10 * time.Second
	maxTokenTTL           = 24 * time.Hour
	maxTokenBytes         = 8 << 10
	maxResponseBytes      = 1 << 20
)

type Role string

const (
	RolePublish   Role = "publish"
	RoleSubscribe Role = "subscribe"
)

// Config contains server URLs and backend-only credentials. Keep AdminKey,
// HMACKey, and TURNRESTSecret on trusted backend processes; never pass them to
// browser clients.
type Config struct {
	BaseURL        string
	AdminKey       string
	HMACKey        []byte
	TURNURL        string
	TURNRESTSecret string
	HTTPClient     *http.Client
	RequestTimeout time.Duration
}

type Client struct {
	baseURL    string
	adminKey   string
	hmacKey    []byte
	turnURL    string
	turnSecret string
	http       *http.Client
}

type Room struct {
	Name         string `json:"room"`
	Participants int    `json:"participants"`
}

type Stats struct {
	ActiveRooms       int     `json:"active_rooms"`
	Publishers        int     `json:"publishers"`
	Subscribers       int     `json:"subscribers"`
	Tracks            int     `json:"tracks"`
	Subscriptions     int     `json:"subscriptions"`
	RTPIngressPackets uint64  `json:"rtp_ingress_packets"`
	RTPForwarded      uint64  `json:"rtp_forwarded_packets"`
	RTPQueueDrops     uint64  `json:"rtp_queue_drops"`
	ProcessCPUSeconds float64 `json:"process_cpu_seconds"`
	ProcessHeapBytes  uint64  `json:"process_heap_alloc_bytes"`
	ProcessGoroutines int     `json:"process_goroutines"`
}

type HTTPError struct {
	StatusCode int
	Message    string
}

func (e *HTTPError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("Hami API returned HTTP %d", e.StatusCode)
	}
	return fmt.Sprintf("Hami API returned HTTP %d: %s", e.StatusCode, e.Message)
}

type tokenClaims struct {
	Room           string   `json:"room"`
	Roles          []string `json:"roles"`
	Subject        string   `json:"sub"`
	Exp            int64    `json:"exp"`
	Iat            int64    `json:"iat"`
	TURNURL        string   `json:"turn_url,omitempty"`
	TURNUsername   string   `json:"turn_username,omitempty"`
	TURNCredential string   `json:"turn_credential,omitempty"`
}

// NewClient validates the server URL and configures a finite request timeout.
func NewClient(config Config) (*Client, error) {
	rawURL := strings.TrimSpace(config.BaseURL)
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" ||
		(parsed.Scheme != "http" && parsed.Scheme != "https") ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("BaseURL must be an absolute http(s) URL without credentials, query, or fragment")
	}
	timeout := config.RequestTimeout
	if timeout == 0 {
		timeout = defaultRequestTimeout
	}
	if timeout < 0 {
		return nil, errors.New("RequestTimeout must be positive")
	}
	turnURL := strings.TrimSpace(config.TURNURL)
	turnSecret := strings.TrimSpace(config.TURNRESTSecret)
	if (turnURL == "") != (turnSecret == "") {
		return nil, errors.New("TURNURL and TURNRESTSecret must be configured together")
	}
	if turnSecret != "" {
		parsedTURNURL, err := url.Parse(turnURL)
		if err != nil || (parsedTURNURL.Scheme != "turn" && parsedTURNURL.Scheme != "turns") ||
			(parsedTURNURL.Host == "" && parsedTURNURL.Opaque == "") {
			return nil, errors.New("TURNURL must be a valid turn: or turns: URL")
		}
		if len(turnSecret) < 32 {
			return nil, errors.New("TURNRESTSecret must contain at least 32 bytes")
		}
	}
	httpClient := config.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: timeout}
	} else {
		clientCopy := *httpClient
		if clientCopy.Timeout == 0 || timeout < clientCopy.Timeout {
			clientCopy.Timeout = timeout
		}
		httpClient = &clientCopy
	}
	return &Client{
		baseURL:    strings.TrimRight(rawURL, "/"),
		adminKey:   config.AdminKey,
		hmacKey:    bytes.TrimSpace(append([]byte(nil), config.HMACKey...)),
		turnURL:    turnURL,
		turnSecret: turnSecret,
		http:       httpClient,
	}, nil
}

// IssueToken creates a server-compatible HMAC token for one room and subject.
// Publish tokens also include subscribe permission, matching serve-mode tokens.
func (c *Client) IssueToken(room, subject string, role Role, ttl time.Duration) (string, error) {
	if len(c.hmacKey) < 32 {
		return "", errors.New("HMACKey must contain at least 32 bytes")
	}
	if err := validateRoomName(room); err != nil {
		return "", err
	}
	if strings.TrimSpace(subject) == "" || len(subject) > 128 {
		return "", errors.New("subject must contain 1 to 128 characters")
	}
	if role != RolePublish && role != RoleSubscribe {
		return "", errors.New("role must be publish or subscribe")
	}
	if ttl < time.Second || ttl > maxTokenTTL {
		return "", fmt.Errorf("token TTL must be at least 1s and no more than %s", maxTokenTTL)
	}
	now := time.Now()
	roles := []string{string(role)}
	if role == RolePublish {
		roles = append(roles, string(RoleSubscribe))
	}
	claims := tokenClaims{
		Room: room, Roles: roles, Subject: subject,
		Exp: now.Add(ttl).Unix(), Iat: now.Unix(),
	}
	if c.turnSecret != "" {
		if strings.Contains(subject, ":") {
			return "", errors.New("TURN REST subject cannot contain ':'")
		}
		effectiveTTL := min(ttl, 10*time.Minute)
		claims.Exp = now.Add(effectiveTTL).Unix()
		username, credential, err := turn.GenerateLongTermTURNRESTCredentials(c.turnSecret, subject, effectiveTTL)
		if err != nil {
			return "", fmt.Errorf("generate TURN REST credentials: %w", err)
		}
		expiryText, _, ok := strings.Cut(username, ":")
		if !ok {
			return "", errors.New("generated TURN REST username has no expiry")
		}
		expiry, err := strconv.ParseInt(expiryText, 10, 64)
		if err != nil {
			return "", fmt.Errorf("parse generated TURN REST expiry: %w", err)
		}
		claims.Exp = expiry
		claims.Iat = time.Now().Unix()
		claims.TURNURL = c.turnURL
		claims.TURNUsername = username
		claims.TURNCredential = credential
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("encode Hami token claims: %w", err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, c.hmacKey)
	_, _ = mac.Write([]byte(encoded))
	return encoded + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func (c *Client) CreateRoom(ctx context.Context, name, codec string) (Room, error) {
	if err := validateRoomName(name); err != nil {
		return Room{}, err
	}
	if strings.TrimSpace(codec) == "" {
		return Room{}, errors.New("codec is required")
	}
	var result Room
	err := c.request(ctx, http.MethodPost, "/admin/rooms", map[string]string{
		"name": name, "codec": codec,
	}, true, http.StatusCreated, &result)
	return result, err
}

func (c *Client) ListRooms(ctx context.Context) ([]string, error) {
	var result struct {
		Rooms []string `json:"rooms"`
	}
	if err := c.request(ctx, http.MethodGet, "/admin/rooms", nil, true, http.StatusOK, &result); err != nil {
		return nil, err
	}
	return result.Rooms, nil
}

func (c *Client) DeleteRoom(ctx context.Context, name string) error {
	if err := validateRoomName(name); err != nil {
		return err
	}
	return c.request(ctx, http.MethodDelete, "/admin/rooms/"+url.PathEscape(name), nil, true, http.StatusOK, nil)
}

// RevokeToken prevents the server from accepting a signed token on future
// requests. The server stores only a hash until token expiry.
func (c *Client) RevokeToken(ctx context.Context, token string) error {
	if strings.TrimSpace(token) == "" || len(token) > maxTokenBytes {
		return errors.New("token must contain 1 to 8192 bytes")
	}
	var result struct {
		Revoked bool `json:"revoked"`
	}
	if err := c.request(ctx, http.MethodPost, "/admin/tokens/revoke", map[string]string{
		"token": token,
	}, true, http.StatusOK, &result); err != nil {
		return err
	}
	if !result.Revoked {
		return errors.New("Hami server did not confirm token revocation")
	}
	return nil
}

func validateRoomName(name string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("room name is required")
	}
	if name != strings.TrimSpace(name) || name == "." || name == ".." ||
		strings.ContainsAny(name, "/\\") || len(name) > 128 {
		return errors.New("room name must be a single path segment of at most 128 characters")
	}
	return nil
}

func (c *Client) Health(ctx context.Context) error {
	var result struct {
		Status string `json:"status"`
	}
	if err := c.request(ctx, http.MethodGet, "/health", nil, false, http.StatusOK, &result); err != nil {
		return err
	}
	if result.Status != "ready" {
		return fmt.Errorf("Hami server is not ready: status %q", result.Status)
	}
	return nil
}

func (c *Client) Stats(ctx context.Context) (Stats, error) {
	var result Stats
	err := c.request(ctx, http.MethodGet, "/stats", nil, c.adminKey != "", http.StatusOK, &result)
	return result, err
}

func (c *Client) request(ctx context.Context, method, path string, body any, admin bool, successStatus int, output any) error {
	if ctx == nil {
		return errors.New("context is required")
	}
	if admin && strings.TrimSpace(c.adminKey) == "" {
		return errors.New("AdminKey is required for room management")
	}
	requestURL, err := url.JoinPath(c.baseURL, path)
	if err != nil {
		return fmt.Errorf("build Hami API URL: %w", err)
	}
	var requestBody io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode Hami API request: %w", err)
		}
		requestBody = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, requestURL, requestBody)
	if err != nil {
		return fmt.Errorf("create Hami API request: %w", err)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if admin {
		request.Header.Set("Authorization", "Bearer "+c.adminKey)
	}
	response, err := c.http.Do(request)
	if err != nil {
		return fmt.Errorf("Hami API request failed: %w", err)
	}
	defer response.Body.Close()
	responseData, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("read Hami API response: %w", err)
	}
	if len(responseData) > maxResponseBytes {
		return errors.New("Hami API response exceeded 1 MiB")
	}
	if response.StatusCode != successStatus {
		var errorBody struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(responseData, &errorBody)
		return &HTTPError{StatusCode: response.StatusCode, Message: errorBody.Error}
	}
	if output == nil {
		return nil
	}
	if err := json.Unmarshal(responseData, output); err != nil {
		return fmt.Errorf("decode Hami API response: %w", err)
	}
	return nil
}
