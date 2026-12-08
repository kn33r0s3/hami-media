package main

import (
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
