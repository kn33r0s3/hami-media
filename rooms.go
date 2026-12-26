// The room manager owns the live room registry and per-room media runtimes.
// Test-only layer-switch, participant, track, metadata, session-resume and
// message-bus models live in room_state_helpers_test.go; they are not used by
// the live serve path.
package main

import (
	"errors"
	"fmt"
	"strings"
	"sync"
)

// --- 9.2 room model -----------------------------------------------------------

// room owns one live room runtime and its drain lifecycle.
type room struct {
	Name           string
	runtime        *m7hRemoteSFUServer
	runtimeFactory func(string) (*m7hRemoteSFUServer, error)
	lifecycleMu    sync.Mutex
	activeOps      int
	closing        bool
	drained        chan struct{}
	drainOnce      sync.Once
	shutdownOnce   sync.Once
	shutdownError  error
}

// roomManager holds room identities on a node (bounded by maxRoomsPerNode).
type roomManager struct {
	mu            sync.RWMutex
	rooms         map[string]*room
	creating      map[string]struct{}
	deleting      map[string]struct{}
	maxRooms      int
	factory       func(string) (*m7hRemoteSFUServer, error)
	onRoomCreated func(string)
	onRoomClosed  func(string)
	closing       bool
	created       *sync.Cond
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

	r := &room{
		Name:           name,
		runtimeFactory: m.factory,
		drained:        make(chan struct{}),
	}
	m.mu.Lock()
	delete(m.creating, name)
	m.created.Broadcast()
	if m.closing {
		m.mu.Unlock()
		return nil, errors.New("room manager is closing")
	}
	if _, exists := m.rooms[name]; exists {
		m.mu.Unlock()
		return nil, fmt.Errorf("room %q already exists", name)
	}
	m.rooms[name] = r
	if m.onRoomCreated != nil {
		m.onRoomCreated(name)
	}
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
	if m.onRoomClosed != nil {
		m.onRoomClosed(name)
	}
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
		if m.onRoomClosed != nil {
			m.onRoomClosed(r.Name)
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
		if r.runtimeFactory == nil {
			r.lifecycleMu.Unlock()
			return nil, nil, fmt.Errorf("room %q has no SFU runtime", r.Name)
		}
		runtime, err := r.runtimeFactory(r.Name)
		if err != nil {
			r.lifecycleMu.Unlock()
			return nil, nil, fmt.Errorf("create room %q media runtime: %w", r.Name, err)
		}
		if runtime == nil {
			r.lifecycleMu.Unlock()
			return nil, nil, fmt.Errorf("create room %q media runtime: factory returned nil", r.Name)
		}
		r.runtime = runtime
	}
	r.activeOps++
	runtime := r.runtime
	r.lifecycleMu.Unlock()

	return runtime, r.runtimeRelease(), nil
}

func (r *room) acquireExistingRuntime() (*m7hRemoteSFUServer, func(), bool) {
	r.lifecycleMu.Lock()
	if r.closing || r.runtime == nil {
		r.lifecycleMu.Unlock()
		return nil, nil, false
	}
	r.activeOps++
	runtime := r.runtime
	r.lifecycleMu.Unlock()
	return runtime, r.runtimeRelease(), true
}

func (r *room) runtimeRelease() func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			r.lifecycleMu.Lock()
			r.activeOps--
			if r.closing && r.activeOps == 0 {
				r.drainOnce.Do(func() { close(r.drained) })
			}
			r.lifecycleMu.Unlock()
		})
	}
}

func (r *room) beginClose() {
	r.lifecycleMu.Lock()
	r.closing = true
	if r.runtime != nil && r.runtime.beginClosing != nil {
		r.runtime.beginClosing()
	}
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
