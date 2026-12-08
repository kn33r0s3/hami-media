package main

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

// --- 9.6 session resume -------------------------------------------------------

// sessionResumeWindow is the agreed window for a dropped client to
// rejoin with its state (60 s, matching audioReconnectWindow).
const sessionResumeWindow = time.Minute

// resumeState is the state kept for a dropped participant.
type resumeState struct {
	ParticipantID string
	RoomName      string
	Role          string
	Metadata      map[string]string
	Tracks        []string // tracks it published
	DroppedAt     time.Time
}

// resumeStore keeps dropped sessions until the window expires.
type resumeStore struct {
	mu     sync.Mutex
	states map[string]*resumeState // key: participantID
}

func newResumeStore() *resumeStore {
	return &resumeStore{states: map[string]*resumeState{}}
}

// drop records a participant's state at drop time.
func (s *resumeStore) drop(st *resumeState) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st.DroppedAt = time.Now()
	s.states[st.ParticipantID] = st
}

// resume returns the stored state if the client rejoins inside the
// window; otherwise it reports expired (and deletes the state).
func (s *resumeStore) resume(participantID string, now time.Time) (*resumeState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.states[participantID]
	if !ok {
		return nil, fmt.Errorf("no resume state for participant %q", participantID)
	}
	if now.Sub(st.DroppedAt) > sessionResumeWindow {
		delete(s.states, participantID)
		return nil, fmt.Errorf("resume window of %s expired for participant %q", sessionResumeWindow, participantID)
	}
	delete(s.states, participantID)
	return st, nil
}

// --- 9.8 data channel (message bus, separate from media) ---------------------

// roomMessage is one data-channel message.
type roomMessage struct {
	RoomID string
	From   string
	Text   string
	At     time.Time
}

// messageBus delivers messages to every participant in a room.
// It is the delivery model the Pion DataChannel wiring must match:
// one message in, one delivery per participant, in send order, with
// no media packets involved.
type messageBus struct {
	mu      sync.Mutex
	inboxes map[string][]roomMessage // participantID -> messages
	rooms   map[string][]string      // roomID -> participantIDs
}

func newMessageBus() *messageBus {
	return &messageBus{inboxes: map[string][]roomMessage{}, rooms: map[string][]string{}}
}

// register records a participant as a message recipient in a room.
func (b *messageBus) register(roomID, participantID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, id := range b.rooms[roomID] {
		if id == participantID {
			return
		}
	}
	b.rooms[roomID] = append(b.rooms[roomID], participantID)
}

// send delivers msg to every participant in the room, including the
// sender (echo, as a data channel does). Returns the recipient count.
func (b *messageBus) send(msg roomMessage) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	recipients := b.rooms[msg.RoomID]
	for _, id := range recipients {
		b.inboxes[id] = append(b.inboxes[id], msg)
	}
	return len(recipients)
}

// inbox returns a copy of a participant's received messages.
func (b *messageBus) inbox(participantID string) []roomMessage {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]roomMessage(nil), b.inboxes[participantID]...)
}

// --- test-only layer-switch authorization contract ---------------------------

// --- 8.3 layer-switch authorization ------------------------------------------

// authorizeLayerSwitch is the layer-switch path gate (§8.3): the token
// must grant "subscribe" to this identity AND the viewer must already
// be allowed on the track being switched. A subscribe-only token for
// another track, a publish-only token, or a forged token all fail.
func authorizeLayerSwitch(verifier *sfuAuthVerifier, token, identity, trackID string, allowedTracks map[string]bool) error {
	if verifier == nil {
		return errors.New("layer switch requires an auth verifier (fail closed)")
	}
	claims, err := verifier.verify(token, "subscribe")
	if err != nil {
		return fmt.Errorf("layer switch denied: %w", err)
	}
	if claims.Subject != identity {
		return errors.New("layer switch denied: token is not for this identity")
	}
	if !allowedTracks[trackID] {
		return fmt.Errorf("layer switch denied: viewer is not subscribed to track %q", trackID)
	}
	return nil
}

// --- test-only room track, subscription and metadata models ------------------

// publishTrack registers a track published by a participant.
func (r *room) publishTrack(publisherID, trackID, codec string, layers []string) error {
	if _, err := codecForRoom(r.Name, codec); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.participants[publisherID]
	if !ok {
		return fmt.Errorf("publisher %q is not in room %q", publisherID, r.Name)
	}
	if !p.CanPublish {
		return fmt.Errorf("participant %q may not publish in room %q", publisherID, r.Name)
	}
	if r.tracks == nil {
		r.tracks = map[string]*roomTrack{}
	}
	n := 0
	for _, t := range r.tracks {
		if t.PublisherID == publisherID {
			n++
		}
	}
	if err := validateTracksPerParticipant(n + 1); err != nil {
		return err
	}
	if _, exists := r.tracks[trackID]; exists {
		return fmt.Errorf("track %q already published in room %q", trackID, r.Name)
	}
	r.tracks[trackID] = &roomTrack{TrackID: trackID, PublisherID: publisherID, Codec: codec, Layers: layers}
	return nil
}

// subscribe records a participant subscribing to a track.
func (r *room) subscribe(participantID, trackID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.participants[participantID]; !ok {
		return fmt.Errorf("participant %q is not in room %q", participantID, r.Name)
	}
	if _, ok := r.tracks[trackID]; !ok {
		return fmt.Errorf("track %q is not published in room %q", trackID, r.Name)
	}
	if r.subscribers == nil {
		r.subscribers = map[string]map[string]bool{}
	}
	if r.subscribers[trackID] == nil {
		r.subscribers[trackID] = map[string]bool{}
	}
	r.subscribers[trackID][participantID] = true
	return nil
}

// subscriberCount returns how many participants subscribe to a track
// (dynacast input, §6.8).
func (r *room) subscriberCount(trackID string) int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.subscribers[trackID])
}

// participantCount returns the number of participants in the room.
func (r *room) participantCount() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.participants)
}

// --- 9.7 metadata propagation -------------------------------------------------

// metadataUpdate is one metadata change fanned out to subscribers.
type metadataUpdate struct {
	RoomID        string
	ParticipantID string
	Metadata      map[string]string
	At            time.Time
}

// setMetadata updates a participant's metadata and returns the update
// to propagate to every subscriber of the room.
func (r *room) setMetadata(participantID string, metadata map[string]string) (metadataUpdate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.participants[participantID]
	if !ok {
		return metadataUpdate{}, fmt.Errorf("participant %q is not in room %q", participantID, r.Name)
	}
	merged := map[string]string{}
	for k, v := range p.Metadata {
		merged[k] = v
	}
	for k, v := range metadata {
		merged[k] = v
	}
	p.Metadata = merged
	return metadataUpdate{RoomID: r.Name, ParticipantID: participantID, Metadata: merged, At: time.Now()}, nil
}

// subscribersOf returns every participant ID subscribed to any track
// in the room (the metadata fan-out audience), plus publishers.
func (r *room) subscribersOf() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	seen := map[string]bool{}
	for _, subs := range r.subscribers {
		for id := range subs {
			seen[id] = true
		}
	}
	for id := range r.participants {
		seen[id] = true
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	return out
}
