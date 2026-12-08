// The room manager owns the live room registry and per-room media runtimes.
// The participant/profile model below remains a separate domain model; the
// signaling runtime owns the active Pion peers and router state.
// Test-only layer-switch, simulated track/subscription, metadata-fan-out,
// session-resume and in-memory message-bus models live in
// room_state_helpers_test.go. They are not wired into the live serve path.
package main

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// --- 9.2 room model -----------------------------------------------------------

// roomParticipant is one participant in a room.
type roomParticipant struct {
	ID         string
	Role       string // "publish" | "subscribe"
	Metadata   map[string]string
	JoinedAt   time.Time
	Muted      bool
	CanPublish bool
}

// roomTrack is a published-track record used by test-only room-model helpers.
type roomTrack struct {
	TrackID     string
	PublisherID string
	Codec       string
	Layers      []string // simulcast layers present, e.g. ["top","middle","base"]
}

// room owns a managed room's participants, profile and media runtime.
type room struct {
	mu           sync.RWMutex
	Name         string
	Profile      profileConfig
	participants map[string]*roomParticipant
	tracks       map[string]*roomTrack            // test-only model state; nil in live rooms
	subscribers  map[string]map[string]bool       // test-only model state; nil in live rooms
	createdAt    time.Time

	runtime       *m7hRemoteSFUServer
	lifecycleMu   sync.Mutex
	activeOps     int
	closing       bool
	drained       chan struct{}
	drainOnce     sync.Once
	shutdownOnce  sync.Once
	shutdownError error
}

// roomManager holds all rooms on a node (bounded by maxRoomsPerNode, §8.4).
type roomManager struct {
	mu       sync.RWMutex
	rooms    map[string]*room
	creating map[string]struct{}
	deleting map[string]struct{}
	maxRooms int
	factory  func(string) (*m7hRemoteSFUServer, error)
	closing  bool
	created  *sync.Cond
}

func newRoomManager() *roomManager {
	return newRoomManagerWithRuntime(nil, maxRoomsPerNode)
}

func newRoomManagerWithRuntime(factory func(string) (*m7hRemoteSFUServer, error), maxRooms int) *roomManager {
	if maxRooms <= 0 || maxRooms > maxRoomsPerNode {
		maxRooms = maxRoomsPerNode
	}
	manager := &roomManager{
		rooms:    map[string]*room{},
		creating: map[string]struct{}{},
		deleting: map[string]struct{}{},
		maxRooms: maxRooms,
		factory:  factory,
	}
	manager.created = sync.NewCond(&manager.mu)
	return manager
}

// createRoom creates a room with its own profile. The codec is
// resolved per room (§6.9).
func (m *roomManager) createRoom(name, codec string, cfg profileConfig) (*room, error) {
	if strings.TrimSpace(name) == "" {
		return nil, errors.New("room name is required")
	}
	if name != strings.TrimSpace(name) || name == "." || name == ".." ||
		strings.ContainsAny(name, "/\\") || len(name) > 128 {
		return nil, errors.New("room name must be a single path segment of at most 128 characters")
	}
	if _, err := codecForRoom(name, codec); err != nil {
		return nil, err
	}
	if err := cfg.validate(); err != nil {
		return nil, fmt.Errorf("room %q profile invalid: %w", name, err)
	}
	m.mu.Lock()
	if m.closing {
		m.mu.Unlock()
		return nil, errors.New("room manager is closing")
	}
	if _, exists := m.rooms[name]; exists {
		m.mu.Unlock()
		return nil, fmt.Errorf("room %q already exists", name)
	}
	if _, exists := m.creating[name]; exists {
		m.mu.Unlock()
		return nil, fmt.Errorf("room %q is already being created", name)
	}
	if _, exists := m.deleting[name]; exists {
		m.mu.Unlock()
		return nil, fmt.Errorf("room %q is being deleted", name)
	}
	if len(m.rooms)+len(m.creating)+len(m.deleting) >= m.maxRooms {
		m.mu.Unlock()
		return nil, fmt.Errorf("room limit reached: max %d rooms", m.maxRooms)
	}
	m.creating[name] = struct{}{}
	m.mu.Unlock()

	var runtime *m7hRemoteSFUServer
	if m.factory != nil {
		var err error
		runtime, err = m.factory(name)
		if err != nil {
			m.mu.Lock()
			delete(m.creating, name)
			m.created.Broadcast()
			m.mu.Unlock()
			return nil, fmt.Errorf("create room %q media runtime: %w", name, err)
		}
	}

	r := &room{
		Name:         name,
		Profile:      cfg,
		participants: map[string]*roomParticipant{},
		createdAt:    time.Now(),
		runtime:      runtime,
		drained:      make(chan struct{}),
	}
	if runtime != nil && runtime.parent != nil && runtime.parent.onRoomCreated != nil {
		runtime.parent.onRoomCreated(name)
	}
	m.mu.Lock()
	delete(m.creating, name)
	m.created.Broadcast()
	if m.closing {
		m.mu.Unlock()
		var closeErr error
		if runtime != nil {
			closeErr = runtime.closeRoom()
		}
		return nil, errors.Join(errors.New("room manager is closing"), closeErr)
	}
	if _, exists := m.rooms[name]; exists {
		m.mu.Unlock()
		duplicateErr := fmt.Errorf("room %q already exists", name)
		if runtime != nil {
			duplicateErr = errors.Join(duplicateErr, runtime.closeRoom())
		}
		return nil, duplicateErr
	}
	m.rooms[name] = r
	m.mu.Unlock()
	return r, nil
}

// getRoom returns a room by name.
func (m *roomManager) getRoom(name string) (*room, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	r, ok := m.rooms[name]
	return r, ok
}

// listRooms returns room names in creation order (map order is not
// stable; callers sort if they need determinism).
func (m *roomManager) listRooms() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]string, 0, len(m.rooms))
	for name := range m.rooms {
		out = append(out, name)
	}
	return out
}

// deleteRoom removes a room entry and drains its live media runtime.
func (m *roomManager) deleteRoom(name string) error {
	m.mu.Lock()
	r, ok := m.rooms[name]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("room %q does not exist", name)
	}
	r.beginClose()
	delete(m.rooms, name)
	m.deleting[name] = struct{}{}
	m.mu.Unlock()
	err := r.shutdown()
	m.mu.Lock()
	delete(m.deleting, name)
	m.created.Broadcast()
	m.mu.Unlock()
	return err
}

func (m *roomManager) closeAll() error {
	m.mu.Lock()
	m.closing = true
	for len(m.creating) != 0 || len(m.deleting) != 0 {
		m.created.Wait()
	}
	rooms := make([]*room, 0, len(m.rooms))
	for _, r := range m.rooms {
		r.beginClose()
		rooms = append(rooms, r)
	}
	m.rooms = make(map[string]*room)
	m.mu.Unlock()

	var errs []error
	for _, r := range rooms {
		if err := r.shutdown(); err != nil {
			errs = append(errs, fmt.Errorf("close room %q: %w", r.Name, err))
		}
	}
	return errors.Join(errs...)
}

func (r *room) acquireRuntime() (*m7hRemoteSFUServer, func(), error) {
	r.lifecycleMu.Lock()
	if r.closing {
		r.lifecycleMu.Unlock()
		return nil, nil, fmt.Errorf("room %q is closing", r.Name)
	}
	if r.runtime == nil {
		r.lifecycleMu.Unlock()
		return nil, nil, fmt.Errorf("room %q has no SFU runtime", r.Name)
	}
	r.activeOps++
	r.lifecycleMu.Unlock()

	var once sync.Once
	release := func() {
		once.Do(func() {
			r.lifecycleMu.Lock()
			r.activeOps--
			if r.closing && r.activeOps == 0 {
				r.drainOnce.Do(func() { close(r.drained) })
			}
			r.lifecycleMu.Unlock()
		})
	}
	return r.runtime, release, nil
}

func (r *room) beginClose() {
	r.lifecycleMu.Lock()
	r.closing = true
	if r.activeOps == 0 {
		r.drainOnce.Do(func() { close(r.drained) })
	}
	r.lifecycleMu.Unlock()
}

func (r *room) shutdown() error {
	r.beginClose()
	<-r.drained
	r.shutdownOnce.Do(func() {
		if r.runtime != nil {
			r.shutdownError = r.runtime.closeRoom()
		}
	})
	return r.shutdownError
}

// join adds a participant to a room.
func (r *room) join(p *roomParticipant) error {
	if p == nil || strings.TrimSpace(p.ID) == "" {
		return errors.New("participant needs an ID")
	}
	if p.Role != "publish" && p.Role != "subscribe" {
		return fmt.Errorf("unknown participant role %q", p.Role)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.participants[p.ID]; exists {
		return fmt.Errorf("participant %q already in room %q", p.ID, r.Name)
	}
	if p.Metadata == nil {
		p.Metadata = map[string]string{}
	}
	p.JoinedAt = time.Now()
	p.CanPublish = p.Role == "publish"
	r.participants[p.ID] = p
	return nil
}

// leave removes a participant and all its subscriptions.
func (r *room) leave(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.participants[id]; !ok {
		return fmt.Errorf("participant %q is not in room %q", id, r.Name)
	}
	delete(r.participants, id)
	for trackID, subs := range r.subscribers {
		delete(subs, id)
		if len(subs) == 0 {
			delete(r.subscribers, trackID)
		}
	}
	return nil
}

// setParticipantMuted updates a participant's mute flag under the room lock.
func (r *room) setParticipantMuted(id string, muted bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.participants[id]
	if !ok {
		return fmt.Errorf("participant %q is not in room %q", id, r.Name)
	}
	p.Muted = muted
	return nil
}

// setParticipantPermissions updates a participant's publish permission under the room lock.
func (r *room) setParticipantPermissions(id string, canPublish bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.participants[id]
	if !ok {
		return fmt.Errorf("participant %q is not in room %q", id, r.Name)
	}
	p.CanPublish = canPublish
	if canPublish {
		p.Role = "publish"
	}
	return nil
}
