// Cluster C §8 — input limits (8.4) and rate limits (8.5).
//
// 8.4 limits: SDP size, candidate count, tracks per participant,
// rooms per node. Each has an exceed-the-limit test in
// cluster_c_section8_test.go. decodeServeJSON caps the whole body of a
// serve-mode request; these are the per-field caps on top of it. The private
// M7-H transport keeps its own larger cap in decodeM7HJSON.
//
// 8.5 rate limits: token-bucket per IP and per account for joins and
// signaling. Limits are stated here so a test can exceed them.
package main

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

// --- 8.4 input limits ---------------------------------------------------------

const (
	maxSDPBytes             = 64 << 10 // 64 KiB SDP — an SDP is text; larger is abuse
	maxICECandidates        = 64       // per participant
	maxTracksPerParticipant = 8
	maxRoomsPerNode         = 5000
	maxSignalingJSONBytes   = 64 << 10

	// maxServeRequestBytes fits one JSON-escaped SDP of maxSDPBytes plus a token
	// and track keys. serve parses bodies before it can check their token.
	maxServeRequestBytes = 2 * maxSDPBytes

	// maxDisplayNameBytes bounds a name that is sent to everyone in the room.
	maxDisplayNameBytes = 256

	// maxEventStreamsPerSubject bounds the event streams of one identity in one
	// room. A new stream replaces the oldest, so a client whose old connections
	// died without notice can reconnect. serveEventReplaceAge limits how often.
	maxEventStreamsPerSubject = 16
)

// Time limits of the serve HTTP listener.
const (
	serveRequestTimeout  = 15 * time.Second // headers and whole body
	serveIdleTimeout     = 3 * time.Minute  // above the 2-minute idle time of common proxies
	serveShutdownTimeout = 5 * time.Second

	// serveTrackWaitTimeout is below the SDK's default 15-second request
	// timeout, so a viewer gets the server's reason instead of a timeout.
	serveTrackWaitTimeout = 10 * time.Second

	// An event stream sends a comment when it is quiet, which keeps proxies from
	// closing it and finds clients that are gone. A blocked write ends it.
	serveEventKeepAlive    = 25 * time.Second
	serveEventWriteTimeout = 10 * time.Second
	// serveEventReplaceAge is how long an event stream is safe from replacement.
	// Without it, too many clients of one identity would replace each other's
	// streams as fast as they reconnect.
	serveEventReplaceAge = 30 * time.Second
)

// validateSDPSize rejects an SDP over the limit.
func validateSDPSize(sdp string) error {
	if len(sdp) > maxSDPBytes {
		return fmt.Errorf("SDP size %d bytes exceeds limit %d", len(sdp), maxSDPBytes)
	}
	if len(sdp) == 0 {
		return errors.New("SDP is empty")
	}
	return nil
}

// validateCandidateCount rejects more candidates than the limit.
func validateCandidateCount(n int) error {
	if n < 0 {
		return errors.New("candidate count is negative")
	}
	if n > maxICECandidates {
		return fmt.Errorf("candidate count %d exceeds limit %d", n, maxICECandidates)
	}
	return nil
}

// validateTracksPerParticipant rejects too many tracks for one participant.
func validateTracksPerParticipant(n int) error {
	if n < 0 {
		return errors.New("track count is negative")
	}
	if n > maxTracksPerParticipant {
		return fmt.Errorf("tracks per participant %d exceeds limit %d", n, maxTracksPerParticipant)
	}
	return nil
}

// validateRoomsPerNode rejects creating a room past the node limit.
func validateRoomsPerNode(current int) error {
	if current < 0 {
		return errors.New("room count is negative")
	}
	if current >= maxRoomsPerNode {
		return fmt.Errorf("rooms per node %d exceeds limit %d", current, maxRoomsPerNode)
	}
	return nil
}

// --- 8.5 rate limits ----------------------------------------------------------

// Rate limits: per-IP is a coarse abuse ceiling only. Nepali mobile
// NAT/CGNAT puts crowds behind one IP; a 10-publisher room plus viewers,
// chat and reconnects legitimately exceeds tiny per-IP caps (measured
// 16 Dec 2026: co-host joins and chat hit 429). Admission caps, token
// auth and per-account limits are the real bound.
const (
	joinLimitPerIPPerMin        = 600
	joinLimitPerAccountPerMin   = 60
	chatLimitPerIPPerMin        = 6000
	chatLimitPerAccountPerMin   = 120
	signalLimitPerIPPerMin      = 6000
	signalLimitPerAccountPerMin = 600
)

// rateLimiter is a fixed-window counter per key. It is deliberately
// simple (no leaky bucket): the window and counts are inspectable in
// tests, and the behaviour at the boundary is exact.
type rateLimiter struct {
	mu          sync.Mutex
	limit       int
	window      time.Duration
	counts      map[string]int
	started     map[string]time.Time
	lastCleanup time.Time
}

func newRateLimiter(limit int, window time.Duration) *rateLimiter {
	return &rateLimiter{limit: limit, window: window, counts: map[string]int{}, started: map[string]time.Time{}}
}

// allow reports whether one more event for key is within the limit.
func (l *rateLimiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.lastCleanup.IsZero() || now.Sub(l.lastCleanup) >= l.window {
		for expiredKey, started := range l.started {
			if now.Sub(started) >= l.window {
				delete(l.started, expiredKey)
				delete(l.counts, expiredKey)
			}
		}
		l.lastCleanup = now
	}
	start, ok := l.started[key]
	if !ok || now.Sub(start) >= l.window {
		l.started[key] = now
		l.counts[key] = 1
		return true
	}
	if l.counts[key] >= l.limit {
		return false
	}
	l.counts[key]++
	return true
}

// joinRateLimits bundles the four §8.5 limiters.
type joinRateLimits struct {
	joinPerIP        *rateLimiter
	joinPerAccount   *rateLimiter
	signalPerIP      *rateLimiter
	signalPerAccount *rateLimiter
}

func newJoinRateLimits() *joinRateLimits {
	return &joinRateLimits{
		joinPerIP:        newRateLimiter(joinLimitPerIPPerMin, time.Minute),
		joinPerAccount:   newRateLimiter(joinLimitPerAccountPerMin, time.Minute),
		signalPerIP:      newRateLimiter(signalLimitPerIPPerMin, time.Minute),
		signalPerAccount: newRateLimiter(signalLimitPerAccountPerMin, time.Minute),
	}
}

// allowJoin checks both the per-IP and per-account join limits.
func (l *joinRateLimits) allowJoin(ip, account string, now time.Time) error {
	if !l.joinPerIP.allow("ip:"+ip, now) {
		return fmt.Errorf("join rate limit exceeded for IP (limit %d/min)", joinLimitPerIPPerMin)
	}
	if !l.joinPerAccount.allow("account:"+account, now) {
		return fmt.Errorf("join rate limit exceeded for account (limit %d/min)", joinLimitPerAccountPerMin)
	}
	return nil
}

// allowSignal checks both the per-IP and per-account signaling limits.
func (l *joinRateLimits) allowSignal(ip, account string, now time.Time) error {
	if !l.signalPerIP.allow("ip:"+ip, now) {
		return fmt.Errorf("signaling rate limit exceeded for IP (limit %d/min)", signalLimitPerIPPerMin)
	}
	if !l.signalPerAccount.allow("account:"+account, now) {
		return fmt.Errorf("signaling rate limit exceeded for account (limit %d/min)", signalLimitPerAccountPerMin)
	}
	return nil
}
