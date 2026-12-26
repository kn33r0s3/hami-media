package main

import (
	"fmt"
	"net/http"
	"strings"
	"time"
)

const maxPeerSignalSDPBytes = 48 << 10

type servePeerSignalRequest struct {
	Token    string `json:"token"`
	To       string `json:"to"`
	SignalID string `json:"signal_id"`
	Kind     string `json:"kind"`
	SDP      string `json:"sdp"`
}

type servePeerSignalEvent struct {
	From     string `json:"from"`
	To       string `json:"to"`
	SignalID string `json:"signal_id"`
	Kind     string `json:"kind"`
	SDP      string `json:"sdp"`
}

// serveHandlePeerSignal is a room-scoped rendezvous endpoint. It forwards only
// SDP offer/answer messages through the authenticated control plane; media and
// DataChannels remain peer-to-peer. Sender identity is derived from the signed
// token, never trusted from the request body.
func serveHandlePeerSignal(w http.ResponseWriter, r *http.Request, server *m7hRemoteSFUServer, state *serveState, room string) {
	if r.Method != http.MethodPost {
		writeM7HJSONError(w, http.StatusMethodNotAllowed, fmt.Errorf("POST required"))
		return
	}
	var request servePeerSignalRequest
	if err := decodeServeJSON(w, r, &request); err != nil {
		writeM7HJSONError(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(request.To) == "" || len(request.To) > 128 ||
		strings.TrimSpace(request.SignalID) == "" || len(request.SignalID) > 128 ||
		strings.ContainsAny(request.SignalID, " \r\n\t") {
		writeM7HJSONError(w, http.StatusBadRequest, fmt.Errorf("to and a bounded signal_id are required"))
		return
	}
	if request.Kind != "offer" && request.Kind != "answer" {
		writeM7HJSONError(w, http.StatusBadRequest, fmt.Errorf("kind must be offer or answer"))
		return
	}
	if len(request.SDP) == 0 || len(request.SDP) > maxPeerSignalSDPBytes {
		writeM7HJSONError(w, http.StatusBadRequest, fmt.Errorf("SDP is empty or exceeds %d bytes", maxPeerSignalSDPBytes))
		return
	}

	var claims *browserSFUTokenClaims
	var err error
	if request.Kind == "offer" {
		claims, err = server.verifyBrowserToken(request.Token, sfuTokenRolePublish, "", room)
		if err != nil {
			claims, err = server.verifyBrowserToken(request.Token, sfuTokenRoleRelay, "", room)
		}
	} else {
		claims, err = server.verifyBrowserToken(request.Token, sfuTokenRoleSubscribe, "", room)
	}
	if err != nil || claims == nil {
		writeM7HJSONError(w, http.StatusUnauthorized, fmt.Errorf("invalid or expired room token or missing peer signaling permission"))
		return
	}
	if claims.Subject == request.To {
		writeM7HJSONError(w, http.StatusBadRequest, fmt.Errorf("a participant cannot signal itself"))
		return
	}
	if !state.hasPeerPresence(claims.Room, request.To) {
		writeM7HJSONError(w, http.StatusConflict, fmt.Errorf("target participant is not connected to room signaling"))
		return
	}
	ip, err := remoteClientIPFromRequest(r)
	if err != nil {
		writeM7HJSONError(w, http.StatusBadRequest, fmt.Errorf("invalid remote client address"))
		return
	}
	if err := state.joinLimits.allowSignal(ip, claims.Subject, time.Now()); err != nil {
		writeM7HJSONError(w, http.StatusTooManyRequests, err)
		return
	}
	_, releaseRoom, err := server.acquireRoom(claims.Room)
	if err != nil {
		writeRoomScopeError(w, err)
		return
	}
	defer releaseRoom()
	roomID := claims.Room
	event := sseEvent{
		Type: "peer-signal",
		Data: servePeerSignalEvent{
			From: claims.Subject, To: request.To, SignalID: request.SignalID,
			Kind: request.Kind, SDP: request.SDP,
		},
	}
	if !state.deliverPeerSignal(roomID, request.To, event) {
		writeM7HJSONError(w, http.StatusServiceUnavailable, fmt.Errorf("target signaling queue is unavailable or full"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeM7HJSON(w, http.StatusAccepted, map[string]string{"accepted": request.SignalID})
}

func serveHandlePeerList(w http.ResponseWriter, r *http.Request, server *m7hRemoteSFUServer, state *serveState, room string) {
	if r.Method != http.MethodGet {
		writeM7HJSONError(w, http.StatusMethodNotAllowed, fmt.Errorf("GET required"))
		return
	}
	token := r.URL.Query().Get("token")
	runtime, roomID, release, err := server.acquireRoomForBrowserToken(token, sfuTokenRoleSubscribe, "", room)
	if err != nil {
		writeM7HJSONError(w, http.StatusUnauthorized, fmt.Errorf("invalid or expired room token"))
		return
	}
	claims, err := verifyBrowserSFUToken(runtime.auth, token, sfuTokenRoleSubscribe, "")
	release()
	if err != nil {
		writeM7HJSONError(w, http.StatusUnauthorized, fmt.Errorf("invalid or expired room token"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeM7HJSON(w, http.StatusOK, map[string]any{"self": claims.Subject, "peers": state.listPeerPresence(roomID)})
}

// sseEventVisibleToSubject keeps SDP and ICE candidates private to the intended
// participant. Other room subscribers never receive the peer signaling body.
func sseEventVisibleToSubject(event sseEvent, subject string) bool {
	if event.Type != "peer-signal" {
		return true
	}
	signal, ok := event.Data.(servePeerSignalEvent)
	return ok && signal.To == subject
}
