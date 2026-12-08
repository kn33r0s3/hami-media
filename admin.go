// The production admin API provides authenticated room create/list/delete.
package main

import (
	"crypto/hmac"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
)

// --- 9.4 admin API ------------------------------------------------------------

// adminServer serves the admin API over a roomManager.
type adminServer struct {
	rooms    *roomManager
	adminKey []byte // bearer secret, compared in constant time
}

func newAdminServer(rooms *roomManager, adminKey []byte) *adminServer {
	return &adminServer{rooms: rooms, adminKey: adminKey}
}

// adminAuth checks the Authorization: Bearer <key> header in constant
// time. Missing/wrong => 401. The key never appears in a response.
func (s *adminServer) adminAuth(r *http.Request) bool {
	if len(s.adminKey) == 0 {
		return false
	}
	got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if got == "" {
		return false
	}
	return hmac.Equal([]byte(got), s.adminKey)
}

func (s *adminServer) requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	if !s.adminAuth(r) {
		writeM7HJSONError(w, http.StatusUnauthorized, errors.New("admin authorization required"))
		return false
	}
	return true
}

func (s *adminServer) roomManagementOnly() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.requireAdmin(w, r) {
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/admin/rooms":
			s.handleCreateRoom(w, r)
		case r.Method == http.MethodGet && r.URL.Path == "/admin/rooms":
			s.handleListRooms(w, r)
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/admin/rooms/"):
			s.handleDeleteRoom(w, r)
		default:
			writeM7HJSONError(w, http.StatusNotFound, errors.New("unknown room management route"))
		}
	})
}

func decodeAdminJSON(r *http.Request, v any) error {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxSignalingJSONBytes))
	if err != nil {
		return err
	}
	return json.Unmarshal(body, v)
}

func writeAdminJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *adminServer) handleCreateRoom(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name  string `json:"name"`
		Codec string `json:"codec"`
	}
	if err := decodeAdminJSON(r, &req); err != nil {
		writeM7HJSONError(w, http.StatusBadRequest, err)
		return
	}
	cfg, err := loadProfileConfig("")
	if err != nil {
		writeM7HJSONError(w, http.StatusInternalServerError, fmt.Errorf("load room profile: %w", err))
		return
	}
	room, err := s.rooms.createRoom(req.Name, req.Codec, cfg)
	if err != nil {
		writeM7HJSONError(w, http.StatusBadRequest, err)
		return
	}
	writeAdminJSON(w, http.StatusCreated, map[string]any{"room": room.Name, "participants": 0})
}

func (s *adminServer) handleListRooms(w http.ResponseWriter, r *http.Request) {
	names := s.rooms.listRooms()
	sort.Strings(names)
	writeAdminJSON(w, http.StatusOK, map[string]any{"rooms": names})
}

func (s *adminServer) handleDeleteRoom(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/admin/rooms/")
	if name == "" || strings.Contains(name, "/") {
		writeM7HJSONError(w, http.StatusNotFound, errors.New("unknown admin route"))
		return
	}
	if err := s.rooms.deleteRoom(name); err != nil {
		writeM7HJSONError(w, http.StatusNotFound, err)
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"deleted": name})
}
