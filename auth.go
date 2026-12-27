// Hami SFU token authentication.
//
// A client that publishes or subscribes sends a signed token in the "token"
// field of its signalling request (POST /publisher or POST /viewer). A token
// expires, names one room, names one identity, and lists the roles it grants.
// Only the holder of the HMAC key can mint one. The key never appears in a
// token, a log line, or command output.
//
// Token format (standard library only):
//
//	token = base64url(JSON claims) "." base64url(HMAC-SHA256(key, base64url(JSON claims)))
//
// Claims:
//
//	{"room":"default","roles":["publish"],"sub":"pub-1","exp":1790000000,"iat":1789996400}
//
//   - room:  the one room this SFU process serves (HAMI_SFU_ROOM, default "default").
//   - roles: any of "publish" and "subscribe".
//   - sub:   required. The request must name the same ID: publisher_id for a
//     publish request, viewer_id for a subscribe request.
//   - exp:   unix seconds. Rejected at or after exp. There is no clock-skew allowance.
//   - iat:   unix seconds the token was minted. Informational only.
//
// Key source (never hardcoded, never logged, never printed). Set exactly one:
//
//   - HAMI_SFU_HMAC_KEY_FILE: path to a file holding the key. Preferred. The
//     file must not be readable by group or other users (chmod 600).
//   - HAMI_SFU_HMAC_KEY: the key itself. Other processes of the same user can
//     read the environment, so prefer the file for real deployments.
//
// The key must be at least 32 bytes. Generate one with: openssl rand -hex 32
//
// Limits: a token cannot be revoked before it expires, so keep TTLs short. A
// 32-byte minimum does not prove randomness; the operator generates the key.
// Tokens travel in the request body, so the SFU must sit behind TLS whenever
// it is reachable from another machine.
//
// Enforcement: authorizeToken is called by the publish and subscribe handlers
// in main.go after the bearer check and before any PeerConnection is created.
// A server started by runM7HSFUServer always has a verifier and sets
// requireAuth, so a missing verifier there fails closed.
//
// Operator minting: main.go -mode=mint-token prints one token to stdout.
// It never prints the key.

package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	sfuTokenRolePublish   = "publish"
	sfuTokenRoleSubscribe = "subscribe"
	sfuTokenRoleRelay     = "relay"

	// sfuTokenMaxTTL is the longest lifetime a minted token may carry.
	sfuTokenMaxTTL = 24 * time.Hour

	// sfuTokenMinKeyBytes is the minimum HMAC key length in bytes.
	sfuTokenMinKeyBytes = 32

	// sfuTokenMaxLength bounds a token's size before any decoding.
	sfuTokenMaxLength = 8 << 10
)

var (
	errSFUAuthNoKey        = errors.New("SFU auth verifier has no key")
	errSFUAuthMissingToken = errors.New("missing token")
	errSFUAuthMalformed    = errors.New("malformed token")
	errSFUAuthBadSignature = errors.New("token signature mismatch")
	errSFUAuthExpired      = errors.New("token expired")
	errSFUAuthWrongRoom    = errors.New("token is not for this room")
	errSFUAuthWrongRole    = errors.New("token does not grant the required role")
	errSFUAuthWrongSubject = errors.New("token is not for this identity")
)

// sfuTokenClaims is the signed payload of an SFU token.
type sfuTokenClaims struct {
	Room    string   `json:"room"`
	Roles   []string `json:"roles"`
	Subject string   `json:"sub"`
	Exp     int64    `json:"exp"`
	Iat     int64    `json:"iat,omitempty"`
}

type browserSFUTokenClaims struct {
	Room           string   `json:"room"`
	Roles          []string `json:"roles"`
	Subject        string   `json:"sub"`
	Exp            int64    `json:"exp"`
	Iat            int64    `json:"iat,omitempty"`
	PublisherScope bool     `json:"publisher_scope,omitempty"`
	Publishers     []string `json:"publishers,omitempty"`
	TURNURL        string   `json:"turn_url,omitempty"`
	TURNUsername   string   `json:"turn_username,omitempty"`
	TURNCredential string   `json:"turn_credential,omitempty"`
}

// A nil publisher scope is the legacy room-wide policy. A present scope is
// authoritative, including an empty list, and can only be minted by the HMAC
// signer.
func browserTokenAllowsPublisher(claims *browserSFUTokenClaims, publisherID string) bool {
	if claims == nil || !claims.PublisherScope {
		return true
	}
	for _, allowed := range claims.Publishers {
		if allowed == publisherID {
			return true
		}
	}
	return false
}

func mintBrowserSFUToken(verifier *sfuAuthVerifier, subject, role string, ttl time.Duration) (string, error) {
	if verifier == nil {
		return "", errSFUAuthNoKey
	}
	return mintBrowserSFUTokenForRoom(verifier, verifier.room, subject, role, ttl)
}

func mintBrowserSFUTokenWithRoles(verifier *sfuAuthVerifier, subject string, roles []string, ttl time.Duration) (string, error) {
	if verifier == nil {
		return "", errSFUAuthNoKey
	}
	return mintBrowserSFUTokenWithRolesForRoom(verifier, verifier.room, subject, roles, ttl)
}

func mintBrowserSFUTokenForRoom(verifier *sfuAuthVerifier, room, subject, role string, ttl time.Duration) (string, error) {
	roles := []string{role}
	if role == sfuTokenRolePublish || role == sfuTokenRoleRelay {
		roles = append(roles, sfuTokenRoleSubscribe)
	}
	return mintBrowserSFUTokenWithRolesForRoom(verifier, room, subject, roles, ttl)
}

func mintBrowserSFUTokenForRoomWithPublishers(verifier *sfuAuthVerifier, room, subject, role string, ttl time.Duration, publishers []string) (string, error) {
	roles := []string{role}
	if role == sfuTokenRolePublish || role == sfuTokenRoleRelay {
		roles = append(roles, sfuTokenRoleSubscribe)
	}
	return mintBrowserSFUTokenWithRolesForRoomAndPublishers(verifier, room, subject, roles, ttl, publishers)
}

func mintBrowserSFUTokenWithRolesForRoom(verifier *sfuAuthVerifier, room, subject string, roles []string, ttl time.Duration) (string, error) {
	return mintBrowserSFUTokenWithRolesForRoomAndPublishers(verifier, room, subject, roles, ttl, nil)
}

func mintBrowserSFUTokenWithRolesForRoomAndPublishers(verifier *sfuAuthVerifier, room, subject string, roles []string, ttl time.Duration, publishers []string) (string, error) {
	if verifier == nil || len(verifier.key) == 0 {
		return "", errSFUAuthNoKey
	}
	if strings.TrimSpace(room) == "" {
		return "", errors.New("browser token room is required")
	}
	if len(roles) == 0 {
		return "", errors.New("browser token requires at least one role")
	}
	seenRoles := make(map[string]struct{}, len(roles))
	for _, role := range roles {
		if !validSFURole(role) {
			return "", fmt.Errorf("unknown browser token role %q", role)
		}
		if _, exists := seenRoles[role]; exists {
			return "", fmt.Errorf("duplicate browser token role %q", role)
		}
		seenRoles[role] = struct{}{}
	}
	if strings.TrimSpace(subject) == "" {
		return "", errors.New("browser token subject is required")
	}
	if ttl <= 0 || ttl > sfuTokenMaxTTL {
		return "", fmt.Errorf("browser token TTL must be > 0 and <= %s", sfuTokenMaxTTL)
	}
	seenPublishers := make(map[string]struct{}, len(publishers))
	for _, publisher := range publishers {
		if strings.TrimSpace(publisher) == "" || strings.TrimSpace(publisher) != publisher || len(publisher) > 128 || strings.Contains(publisher, ",") {
			return "", errors.New("browser token publisher IDs must be 1 to 128 characters without surrounding whitespace or commas")
		}
		if _, exists := seenPublishers[publisher]; exists {
			return "", fmt.Errorf("duplicate browser token publisher ID %q", publisher)
		}
		seenPublishers[publisher] = struct{}{}
	}
	effectiveTTL := ttl
	if verifier.turnSecret != "" {
		effectiveTTL = min(ttl, sfuTURNRESTCredentialTTL)
	}
	claims := browserSFUTokenClaims{Room: room, Roles: append([]string(nil), roles...), Subject: subject, Exp: time.Now().Add(effectiveTTL).Unix(), Iat: time.Now().Unix()}
	if publishers != nil {
		claims.PublisherScope = true
		claims.Publishers = append([]string{}, publishers...)
	}
	if verifier.turnSecret != "" {
		claims.TURNURL = verifier.turnURL
		username, credential, err := generateSFUTURNRESTCredentials(verifier.turnSecret, subject, effectiveTTL)
		if err != nil {
			return "", fmt.Errorf("mint browser TURN REST credentials: %w", err)
		}
		claims.TURNUsername, claims.TURNCredential = username, credential
	} else if verifier.turnURL != "" && verifier.turnUsername != "" && verifier.turnPassword != "" {
		claims.TURNURL = verifier.turnURL
		claims.TURNUsername = verifier.turnUsername
		claims.TURNCredential = verifier.turnPassword
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("encode browser token: %w", err)
	}
	return signSFUPayload(verifier.key, payload), nil
}

func verifyBrowserSFUToken(verifier *sfuAuthVerifier, token, requiredRole, identity string) (*browserSFUTokenClaims, error) {
	if verifier == nil {
		return nil, errSFUAuthNoKey
	}
	return verifyBrowserSFUTokenForRoom(verifier, token, requiredRole, identity, verifier.room)
}

func verifyBrowserSFUTokenForRoom(verifier *sfuAuthVerifier, token, requiredRole, identity, expectedRoom string) (*browserSFUTokenClaims, error) {
	if verifier == nil || len(verifier.key) == 0 {
		return nil, errSFUAuthNoKey
	}
	if len(token) == 0 || len(token) > sfuTokenMaxLength {
		return nil, errSFUAuthMalformed
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, errSFUAuthMalformed
	}
	payload, err := base64.RawURLEncoding.Strict().DecodeString(parts[0])
	if err != nil {
		return nil, errSFUAuthMalformed
	}
	signature, err := base64.RawURLEncoding.Strict().DecodeString(parts[1])
	if err != nil {
		return nil, errSFUAuthMalformed
	}
	mac := hmac.New(sha256.New, verifier.key)
	_, _ = mac.Write([]byte(parts[0]))
	if subtle.ConstantTimeCompare(signature, mac.Sum(nil)) != 1 {
		return nil, errSFUAuthBadSignature
	}
	var claims browserSFUTokenClaims
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&claims); err != nil {
		return nil, errSFUAuthMalformed
	}
	now := time.Now()
	if claims.Exp <= now.Unix() {
		return nil, errSFUAuthExpired
	}
	if claims.Iat != 0 && (claims.Iat > now.Unix() || claims.Exp-claims.Iat > int64(sfuTokenMaxTTL.Seconds())) {
		return nil, errSFUAuthExpired
	}
	if strings.TrimSpace(claims.Room) == "" || (expectedRoom != "" && claims.Room != expectedRoom) {
		return nil, errSFUAuthWrongRoom
	}
	if strings.TrimSpace(identity) != "" && claims.Subject != identity {
		return nil, errSFUAuthWrongSubject
	}
	if (claims.TURNURL == "") != (claims.TURNUsername == "" && claims.TURNCredential == "") || (claims.TURNURL != "" && (claims.TURNUsername == "" || claims.TURNCredential == "")) {
		return nil, errSFUAuthMalformed
	}
	if claims.TURNURL != "" && (claims.Iat == 0 || claims.Exp-claims.Iat > int64(sfuTURNRESTCredentialTTL.Seconds())) {
		return nil, errSFUAuthExpired
	}
	for _, role := range claims.Roles {
		if role == requiredRole {
			return &claims, nil
		}
	}
	return nil, errSFUAuthWrongRole
}

// sfuAuthVerifier mints and verifies SFU tokens for one room with one key.
type sfuAuthVerifier struct {
	key          []byte
	room         string
	turnURL      string
	turnSecret   string
	turnUsername string
	turnPassword string
}

// validSFURole reports whether role is one the SFU grants.
func validSFURole(role string) bool {
	return role == sfuTokenRolePublish || role == sfuTokenRoleSubscribe || role == sfuTokenRoleRelay
}

// newSFUAuthVerifier builds a verifier for one room. The key is copied so the
// caller cannot change it afterwards.
func newSFUAuthVerifier(key []byte, room string) (*sfuAuthVerifier, error) {
	if len(key) < sfuTokenMinKeyBytes {
		return nil, fmt.Errorf("HMAC key is %d bytes, want at least %d", len(key), sfuTokenMinKeyBytes)
	}
	if strings.TrimSpace(room) == "" {
		return nil, errors.New("SFU room is required")
	}
	return &sfuAuthVerifier{key: append([]byte(nil), key...), room: room}, nil
}

// readSFUKeyFile reads the key from a file that only its owner can read.
func readSFUKeyFile(path string) ([]byte, error) {
	return readOwnerOnlySecretFile(path, "HMAC key file")
}

// loadSFUAuthKey returns the HMAC key from exactly one configured source.
// Error messages never include the key.
func loadSFUAuthKey() ([]byte, error) {
	keyFile := strings.TrimSpace(os.Getenv("HAMI_SFU_HMAC_KEY_FILE"))
	keyEnv := strings.TrimSpace(os.Getenv("HAMI_SFU_HMAC_KEY"))
	if keyFile != "" && keyEnv != "" {
		return nil, errors.New("set only one of HAMI_SFU_HMAC_KEY_FILE and HAMI_SFU_HMAC_KEY")
	}
	var key []byte
	switch {
	case keyFile != "":
		fileKey, err := readSFUKeyFile(keyFile)
		if err != nil {
			return nil, err
		}
		key = fileKey
	case keyEnv != "":
		key = []byte(keyEnv)
	default:
		return nil, errors.New("no HMAC key configured: set HAMI_SFU_HMAC_KEY_FILE (preferred) or HAMI_SFU_HMAC_KEY")
	}
	if len(key) < sfuTokenMinKeyBytes {
		return nil, fmt.Errorf("HMAC key is %d bytes, want at least %d", len(key), sfuTokenMinKeyBytes)
	}
	if err := rejectPlaceholderSecret("the HMAC key", string(key)); err != nil {
		return nil, err
	}
	return key, nil
}

// rejectPlaceholderSecret refuses the example values in deploy/. They are long
// enough to pass the length checks, but they are public.
func rejectPlaceholderSecret(name, value string) error {
	if strings.Contains(strings.ToUpper(value), "REPLACE_WITH") {
		return fmt.Errorf("%s is still the published placeholder; generate one with: openssl rand -hex 32", name)
	}
	return nil
}

// sfuAuthRoom returns the room this SFU process serves: HAMI_SFU_ROOM, or
// "default" when unset.
func sfuAuthRoom() string {
	if room := strings.TrimSpace(os.Getenv("HAMI_SFU_ROOM")); room != "" {
		return room
	}
	return "default"
}

// loadSFUAuthVerifier builds the verifier for this process from the
// environment. runM7HSFUServer calls it at startup and refuses to start on error.
func loadSFUAuthVerifier() (*sfuAuthVerifier, error) {
	key, err := loadSFUAuthKey()
	if err != nil {
		return nil, err
	}
	verifier, err := newSFUAuthVerifier(key, sfuAuthRoom())
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(os.Getenv("HAMI_SFU_TURN_REST_SECRET_FILE")) != "" ||
		strings.TrimSpace(os.Getenv("HAMI_SFU_TURN_REST_SECRET")) != "" ||
		strings.TrimSpace(os.Getenv("HAMI_SFU_TURN_USERNAME")) != "" {
		config, configured, err := sfuTURNConfigFromEnv()
		if err != nil {
			return nil, fmt.Errorf("load SFU TURN config: %w", err)
		}
		if config.RESTSecret != "" {
			if !configured {
				return nil, errors.New("TURN REST mode configuration is incomplete")
			}
			verifier.turnURL = config.URL
			verifier.turnSecret = config.RESTSecret
		} else if configured && config.Username != "" {
			if strings.TrimSpace(os.Getenv("HAMI_SFU_TURN_URL")) == "" {
				return nil, errors.New("HAMI_SFU_TURN_URL is required with static TURN credentials")
			}
			if config.Password == "" {
				return nil, errors.New("HAMI_SFU_TURN_PASSWORD or HAMI_SFU_TURN_PASSWORD_FILE is required with HAMI_SFU_TURN_USERNAME")
			}
			verifier.turnURL = config.URL
			verifier.turnUsername = config.Username
			verifier.turnPassword = config.Password
		}
	}
	return verifier, nil
}

// sfuChildEnv returns this process's environment with any inherited SFU key
// and room removed, plus the exact key and room for a child SFU process. The
// harness uses it so the child verifies tokens minted with the same key.
func sfuChildEnv(keyText string) []string {
	env := make([]string, 0, len(os.Environ())+2)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "HAMI_SFU_HMAC_KEY") || strings.HasPrefix(kv, "HAMI_SFU_ROOM=") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "HAMI_SFU_HMAC_KEY="+keyText, "HAMI_SFU_ROOM=default")
}

// signSFUPayload returns base64url(payload) "." base64url(HMAC-SHA256(key, base64url(payload))).
func signSFUPayload(key, payload []byte) string {
	payloadB64 := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(payloadB64))
	return payloadB64 + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// mint signs claims. It refuses claims that would not verify: no subject, no
// roles or an unknown role, an expiry that is not in the future, or a lifetime
// longer than sfuTokenMaxTTL. An empty room defaults to the verifier's room.
func (v *sfuAuthVerifier) mint(claims sfuTokenClaims) (string, error) {
	if v == nil || len(v.key) == 0 {
		return "", errSFUAuthNoKey
	}
	now := time.Now()
	if claims.Room == "" {
		claims.Room = v.room
	}
	if strings.TrimSpace(claims.Subject) == "" {
		return "", errors.New("token must name a subject")
	}
	if len(claims.Roles) == 0 {
		return "", errors.New("token must grant at least one role")
	}
	for _, role := range claims.Roles {
		if !validSFURole(role) {
			return "", fmt.Errorf("unknown token role %q", role)
		}
	}
	if claims.Exp <= now.Unix() {
		return "", fmt.Errorf("token expiry %d is not in the future", claims.Exp)
	}
	if time.Unix(claims.Exp, 0).Sub(now) > sfuTokenMaxTTL {
		return "", fmt.Errorf("token lifetime exceeds %s", sfuTokenMaxTTL)
	}
	if claims.Iat == 0 {
		claims.Iat = now.Unix()
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("encode token claims: %w", err)
	}
	return signSFUPayload(v.key, payload), nil
}

// mintSFUToken mints a token for one room and subject, with the given roles,
// valid for ttl from now.
func (v *sfuAuthVerifier) mintSFUToken(room, subject string, roles []string, ttl time.Duration) (string, error) {
	return v.mint(sfuTokenClaims{
		Room: room, Roles: roles, Subject: subject,
		Exp: time.Now().Add(ttl).Unix(),
	})
}

// verify checks, in order: size and shape, strict base64, signature (constant
// time), claim JSON, expiry, room, and role. It returns the claims on success.
// The caller must still check the subject; authorizeToken does that.
func (v *sfuAuthVerifier) verify(token, role string) (*sfuTokenClaims, error) {
	if v == nil {
		return nil, errSFUAuthNoKey
	}
	return v.verifyForRoom(token, role, v.room)
}

func (v *sfuAuthVerifier) verifyForRoom(token, role, expectedRoom string) (*sfuTokenClaims, error) {
	if v == nil || len(v.key) == 0 {
		return nil, errSFUAuthNoKey
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, errSFUAuthMissingToken
	}
	if len(token) > sfuTokenMaxLength {
		return nil, errSFUAuthMalformed
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, errSFUAuthMalformed
	}
	payload, err := base64.RawURLEncoding.Strict().DecodeString(parts[0])
	if err != nil {
		return nil, errSFUAuthMalformed
	}
	sig, err := base64.RawURLEncoding.Strict().DecodeString(parts[1])
	if err != nil {
		return nil, errSFUAuthMalformed
	}
	mac := hmac.New(sha256.New, v.key)
	_, _ = mac.Write([]byte(parts[0]))
	if subtle.ConstantTimeCompare(sig, mac.Sum(nil)) != 1 {
		return nil, errSFUAuthBadSignature
	}
	var claims sfuTokenClaims
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&claims); err != nil {
		return nil, errSFUAuthMalformed
	}
	if !time.Now().Before(time.Unix(claims.Exp, 0)) {
		return nil, errSFUAuthExpired
	}
	if strings.TrimSpace(claims.Room) == "" || (expectedRoom != "" && claims.Room != expectedRoom) {
		return nil, errSFUAuthWrongRoom
	}
	if !validSFURole(role) {
		return nil, errSFUAuthWrongRole
	}
	for _, granted := range claims.Roles {
		if granted == role {
			return &claims, nil
		}
	}
	return nil, errSFUAuthWrongRole
}

func runMintBrowserToken(room, subject, role string, ttl time.Duration, publishers []string) error {
	verifier, err := loadSFUAuthVerifier()
	if err != nil {
		return err
	}
	if strings.TrimSpace(room) == "" {
		room = verifier.room
	}
	token, err := mintBrowserSFUTokenForRoomWithPublishers(verifier, room, subject, role, ttl, publishers)
	if err != nil {
		return err
	}
	fmt.Println(token)
	return nil
}

// runMintToken implements -mode=mint-token. It prints one token to stdout and
// never prints the key. The operator is responsible for selecting an active room.
func runMintToken(room, rolesFlag, subject string, ttl time.Duration) error {
	verifier, err := loadSFUAuthVerifier()
	if err != nil {
		return err
	}
	if room == "" {
		room = verifier.room
	}
	if strings.TrimSpace(subject) == "" {
		return errors.New("-token-subject is required (the publisher or viewer ID)")
	}
	if ttl <= 0 || ttl > sfuTokenMaxTTL {
		return fmt.Errorf("-token-ttl must be above 0 and at most %s", sfuTokenMaxTTL)
	}
	var roles []string
	for _, role := range strings.Split(rolesFlag, ",") {
		role = strings.TrimSpace(role)
		if role == "" {
			continue
		}
		if !validSFURole(role) {
			return fmt.Errorf("unknown token role %q (want %q, %q, or %q)", role, sfuTokenRolePublish, sfuTokenRoleSubscribe, sfuTokenRoleRelay)
		}
		roles = append(roles, role)
	}
	hasRelay, hasSubscribe := false, false
	for _, role := range roles {
		hasRelay = hasRelay || role == sfuTokenRoleRelay
		hasSubscribe = hasSubscribe || role == sfuTokenRoleSubscribe
	}
	if hasRelay && !hasSubscribe {
		roles = append(roles, sfuTokenRoleSubscribe)
	}
	token, err := verifier.mintSFUToken(room, subject, roles, ttl)
	if err != nil {
		return err
	}
	fmt.Println(token)
	return nil
}

// authorizeToken is called by the publish and subscribe handlers after their
// bearer check and before any PeerConnection is created. It returns false, after
// writing a 401, unless the token grants role to identity. Every rejection
// returns the same generic message.
//
// When no verifier is set and requireAuth is false, it allows the request.
// Only servers built by hand in unit-test fixtures take that path. A server
// built by runM7HSFUServer sets requireAuth, so it fails closed.
func (server *m7hRemoteSFUServer) authorizeToken(w http.ResponseWriter, token, role, identity string) bool {
	if server.auth == nil {
		if server.requireAuth {
			writeM7HJSONError(w, http.StatusUnauthorized, errors.New("invalid or expired token"))
			return false
		}
		return true
	}
	claims, err := server.auth.verify(token, role)
	if err == nil && (strings.TrimSpace(identity) == "" || claims.Subject != identity) {
		err = errSFUAuthWrongSubject
	}
	if err != nil {
		writeM7HJSONError(w, http.StatusUnauthorized, errors.New("invalid or expired token"))
		return false
	}
	return true
}
