package main

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
)

func TestRoomManagerStores5000LazyRoomIdentities(t *testing.T) {
	cfg, err := loadProfileConfig("")
	if err != nil {
		t.Fatal(err)
	}

	var runtimeCreates atomic.Int32
	manager := newRoomManagerWithRuntime(func(name string) (*m7hRemoteSFUServer, error) {
		runtimeCreates.Add(1)
		return &m7hRemoteSFUServer{roomID: name}, nil
	}, maxRoomsPerNode)
	t.Cleanup(func() {
		if err := manager.closeAll(); err != nil {
			t.Errorf("close room manager: %v", err)
		}
	})

	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)

	const roomCount = 5000
	const workers = 32
	jobs := make(chan int)
	errorsFound := make(chan error, 1)
	var creators sync.WaitGroup
	for range workers {
		creators.Add(1)
		go func() {
			defer creators.Done()
			for index := range jobs {
				name := fmt.Sprintf("capacity-room-%04d", index)
				if _, err := manager.createRoom(name, "H264", cfg); err != nil {
					select {
					case errorsFound <- fmt.Errorf("create %s: %w", name, err):
					default:
					}
				}
			}
		}()
	}
	for index := range roomCount {
		jobs <- index
	}
	close(jobs)
	creators.Wait()
	select {
	case err := <-errorsFound:
		t.Fatal(err)
	default:
	}

	if got := len(manager.listRooms()); got != roomCount {
		t.Fatalf("room identities = %d, want %d", got, roomCount)
	}
	for _, index := range []int{0, roomCount / 2, roomCount - 1} {
		name := fmt.Sprintf("capacity-room-%04d", index)
		if _, ok := manager.getRoom(name); !ok {
			t.Errorf("room lookup missed %q", name)
		}
	}
	if got := runtimeCreates.Load(); got != 0 {
		t.Fatalf("idle room runtime creations = %d, want 0", got)
	}
	{
		stats := (&m7hRemoteSFUServer{rooms: manager}).statsSnapshot()
		if stats.RoomCount != roomCount || len(stats.Rooms) != roomCount {
			t.Fatalf("idle room stats = %d rooms/%d entries, want %d", stats.RoomCount, len(stats.Rooms), roomCount)
		}
	}
	if got := runtimeCreates.Load(); got != 0 {
		t.Fatalf("stats snapshot initialized %d idle room runtimes, want 0", got)
	}
	if _, err := manager.createRoom("capacity-room-over-limit", "H264", cfg); err == nil {
		t.Fatalf("room manager accepted an identity beyond its %d-room ceiling", maxRoomsPerNode)
	}

	runtime.GC()
	var after runtime.MemStats
	runtime.ReadMemStats(&after)
	heapDelta := int64(after.HeapAlloc) - int64(before.HeapAlloc)
	t.Logf("ROOM_IDENTITIES rooms=%d runtime_creations=%d heap_delta_after_gc_bytes=%d heap_bytes_per_room=%.1f",
		roomCount, runtimeCreates.Load(), heapDelta, float64(heapDelta)/roomCount)

	first, _ := manager.getRoom("capacity-room-0000")
	second, _ := manager.getRoom("capacity-room-0001")
	for _, room := range []*room{first, second} {
		if err := room.join(&roomParticipant{ID: "same-participant", Role: "publish"}); err != nil {
			t.Fatalf("join same participant in separate room: %v", err)
		}
	}
	firstState := roomModelStateFor(first)
	firstState.mu.RLock()
	firstParticipants := len(firstState.participants)
	firstState.mu.RUnlock()
	secondState := roomModelStateFor(second)
	secondState.mu.RLock()
	secondParticipants := len(secondState.participants)
	secondState.mu.RUnlock()
	if firstParticipants != 1 || secondParticipants != 1 {
		t.Fatalf("participant state crossed rooms: first=%d second=%d", firstParticipants, secondParticipants)
	}

	deleteJobs := make(chan int)
	deleteErrors := make(chan error, 1)
	var deleters sync.WaitGroup
	for range workers {
		deleters.Add(1)
		go func() {
			defer deleters.Done()
			for index := range deleteJobs {
				name := fmt.Sprintf("capacity-room-%04d", index)
				if err := manager.deleteRoom(name); err != nil {
					select {
					case deleteErrors <- fmt.Errorf("delete %s: %w", name, err):
					default:
					}
				}
			}
		}()
	}
	for index := range roomCount {
		deleteJobs <- index
	}
	close(deleteJobs)
	deleters.Wait()
	select {
	case err := <-deleteErrors:
		t.Fatal(err)
	default:
	}
	if got := len(manager.listRooms()); got != 0 {
		t.Fatalf("rooms after concurrent deletion = %d, want 0", got)
	}

	if _, err := manager.createRoom("capacity-room-0000", "H264", cfg); err != nil {
		t.Fatalf("reuse room identity after deletion: %v", err)
	}
	if err := manager.deleteRoom("capacity-room-0000"); err != nil {
		t.Fatalf("delete reused room identity: %v", err)
	}
}

func TestRoomRuntimeIsLazyAndConcurrentInitializationIsSingle(t *testing.T) {
	cfg, err := loadProfileConfig("")
	if err != nil {
		t.Fatal(err)
	}

	var runtimeCreates atomic.Int32
	var roomsOpened atomic.Int32
	var roomsClosed atomic.Int32
	state := newServeState()
	manager := newRoomManagerWithRuntime(func(name string) (*m7hRemoteSFUServer, error) {
		runtimeCreates.Add(1)
		return &m7hRemoteSFUServer{roomID: name}, nil
	}, 2)
	manager.onRoomCreated = func(name string) {
		roomsOpened.Add(1)
		state.openRoom(name)
	}
	manager.onRoomClosed = func(name string) {
		roomsClosed.Add(1)
		state.closeRoom(name)
	}

	room, err := manager.createRoom("lazy-room", "H264", cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := roomsOpened.Load(); got != 1 {
		t.Fatalf("room-open callbacks after identity creation = %d, want 1", got)
	}
	if got := runtimeCreates.Load(); got != 0 {
		t.Fatalf("runtime factory called during room creation %d times, want 0", got)
	}

	const workers = 32
	runtimes := make(chan *m7hRemoteSFUServer, workers)
	errorsFound := make(chan error, workers)
	var callers sync.WaitGroup
	for range workers {
		callers.Add(1)
		go func() {
			defer callers.Done()
			runtime, release, err := room.acquireRuntime()
			if err != nil {
				errorsFound <- err
				return
			}
			runtimes <- runtime
			release()
		}()
	}
	callers.Wait()
	close(runtimes)
	close(errorsFound)
	for err := range errorsFound {
		t.Errorf("acquire lazy runtime: %v", err)
	}
	var onlyRuntime *m7hRemoteSFUServer
	for runtime := range runtimes {
		if onlyRuntime == nil {
			onlyRuntime = runtime
		} else if runtime != onlyRuntime {
			t.Fatal("concurrent acquisitions returned different room runtimes")
		}
	}
	if got := runtimeCreates.Load(); got != 1 {
		t.Fatalf("runtime factory calls = %d, want 1", got)
	}
	if got := roomsOpened.Load(); got != 1 {
		t.Fatalf("room-open callbacks = %d, want 1", got)
	}
	if err := manager.deleteRoom("lazy-room"); err != nil {
		t.Fatalf("delete lazy room: %v", err)
	}
	if got := roomsClosed.Load(); got != 1 {
		t.Fatalf("room-close callbacks = %d, want 1", got)
	}
	state.mu.Lock()
	firstRoomClosed := state.closedRooms["lazy-room"]
	state.mu.Unlock()
	if !firstRoomClosed {
		t.Fatal("deleting an initialized room did not close its serve state")
	}

	state.mu.Lock()
	state.closedRooms["uninitialized-room"] = true
	state.mu.Unlock()
	if _, err := manager.createRoom("uninitialized-room", "H264", cfg); err != nil {
		t.Fatalf("create room without initializing its runtime: %v", err)
	}
	state.mu.Lock()
	recreatedRoomClosed := state.closedRooms["uninitialized-room"]
	state.mu.Unlock()
	if recreatedRoomClosed {
		t.Fatal("creating an idle room did not reopen its serve state")
	}
	if err := manager.deleteRoom("uninitialized-room"); err != nil {
		t.Fatalf("delete room without initializing its runtime: %v", err)
	}
	if got := runtimeCreates.Load(); got != 1 {
		t.Fatalf("factory calls after deleting an idle room = %d, want 1", got)
	}
	if got := roomsOpened.Load(); got != 2 {
		t.Fatalf("room-open callbacks after second identity = %d, want 2", got)
	}
	if got := roomsClosed.Load(); got != 2 {
		t.Fatalf("room-close callbacks after deleting idle room = %d, want 2", got)
	}
	state.mu.Lock()
	idleRoomClosed := state.closedRooms["uninitialized-room"]
	state.mu.Unlock()
	if !idleRoomClosed {
		t.Fatal("deleting an idle room did not close its serve state")
	}
}
