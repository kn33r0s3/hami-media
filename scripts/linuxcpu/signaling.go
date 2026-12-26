//go:build unix

package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"
	"golang.org/x/net/websocket"
)

const (
	experimentRoom = "demo"
	liveKitIssuer  = "linuxcpu" // the API key name in LIVEKIT_KEYS
	tokenLifetime  = 30 * time.Minute
)

// signaling connects peers to one server; media handling is shared.
type signaling interface {
	publish(track *webrtc.TrackLocalStaticRTP) error
	subscribe(identity string, v *viewer, onTrack func(*webrtc.TrackRemote, *webrtc.RTPReceiver)) error
	close()
}

func sign(secret, text string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(text))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func encodeJSON(value any) string {
	data, _ := json.Marshal(value) // maps of strings, numbers and booleans always encode
	return base64.RawURLEncoding.EncodeToString(data)
}

func gatherOffer(peer *webrtc.PeerConnection) (string, error) {
	offer, err := peer.CreateOffer(nil)
	if err != nil {
		return "", err
	}
	gathered := webrtc.GatheringCompletePromise(peer)
	if err := peer.SetLocalDescription(offer); err != nil {
		return "", err
	}
	<-gathered
	return peer.LocalDescription().SDP, nil
}

func waitConnected(peer *webrtc.PeerConnection, negotiate func() error) error {
	connected := make(chan struct{})
	var once sync.Once
	peer.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateConnected {
			once.Do(func() { close(connected) })
		}
	})
	if err := negotiate(); err != nil {
		return err
	}
	select {
	case <-connected:
		return nil
	case <-time.After(connectTimeout):
		return errors.New("peer did not connect")
	}
}

type hamiSignaling struct {
	api          *webrtc.API
	base, secret string
	publisher    *webrtc.PeerConnection
	trackOnce    sync.Once
	trackID      string
	trackErr     error
}

func (h *hamiSignaling) token(subject string, roles ...string) string {
	now := time.Now().Unix()
	claims := encodeJSON(map[string]any{
		"room": experimentRoom, "roles": roles, "sub": subject, "iat": now, "exp": now + int64(tokenLifetime.Seconds()),
	})
	return claims + "." + sign(h.secret, claims)
}

func (h *hamiSignaling) exchange(path string, request map[string]any, peer *webrtc.PeerConnection) error {
	body, err := json.Marshal(request)
	if err != nil {
		return err
	}
	response, err := http.Post(h.base+path, "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return err
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("%s returned %d: %s", path, response.StatusCode, data)
	}
	var answer struct {
		Answer string `json:"answer"`
	}
	if err := json.Unmarshal(data, &answer); err != nil {
		return err
	}
	return peer.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer.Answer})
}

func (h *hamiSignaling) publish(track *webrtc.TrackLocalStaticRTP) error {
	peer, err := h.api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return err
	}
	h.publisher = peer
	if _, err := peer.AddTransceiverFromTrack(track, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly}); err != nil {
		return err
	}
	return waitConnected(peer, func() error {
		offer, err := gatherOffer(peer)
		if err != nil {
			return err
		}
		return h.exchange("/publisher", map[string]any{
			"publisher_id": "publisher", "offer": offer, "token": h.token("publisher", "publish", "subscribe"),
		}, peer)
	})
}

// publishedTrack waits for the server to list the publisher's track.
func (h *hamiSignaling) publishedTrack() (string, error) {
	h.trackOnce.Do(func() {
		h.trackErr = errors.New("published track was not listed")
		for range 100 {
			response, err := http.Get(h.base + "/rooms/" + experimentRoom + "/members?" + url.Values{"token": {h.token("reader", "subscribe")}}.Encode())
			if err != nil {
				h.trackErr = errors.New("member list request failed") // the URL holds a token; do not print it
				return
			}
			var list struct {
				Members []struct {
					Tracks []struct {
						ID string `json:"id"`
					} `json:"tracks"`
				} `json:"members"`
			}
			err = json.NewDecoder(response.Body).Decode(&list)
			_ = response.Body.Close()
			if err == nil && len(list.Members) > 0 && len(list.Members[0].Tracks) > 0 {
				h.trackID, h.trackErr = list.Members[0].Tracks[0].ID, nil
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
	return h.trackID, h.trackErr
}

func (h *hamiSignaling) subscribe(identity string, v *viewer, onTrack func(*webrtc.TrackRemote, *webrtc.RTPReceiver)) error {
	trackID, err := h.publishedTrack()
	if err != nil {
		return err
	}
	peer, err := h.api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return err
	}
	v.peer = peer
	peer.OnTrack(onTrack)
	if _, err := peer.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		return err
	}
	return waitConnected(peer, func() error {
		offer, err := gatherOffer(peer)
		if err != nil {
			return err
		}
		return h.exchange("/viewer", map[string]any{
			"viewer_id": identity, "offer": offer, "token": h.token(identity, "subscribe"),
			"key": map[string]string{"publisher_id": "publisher", "track_id": trackID},
		}, peer)
	})
}

func (h *hamiSignaling) close() {
	if h.publisher != nil {
		_ = h.publisher.Close()
	}
}

// Minimal protobuf for LiveKit's signal protocol. Only length-delimited and
// varint fields are needed; field numbers are from livekit_rtc.proto.
const (
	requestOffer, requestAnswer, requestAddTrack, requestPing           = 1, 2, 4, 14
	responseAnswer, responseOffer, responseTrickle, responseTrackPublic = 2, 3, 4, 6
)

func protoVarint(field int, value uint64) []byte {
	return binary.AppendUvarint(binary.AppendUvarint(nil, uint64(field)<<3), value)
}

func protoBytes(field int, value []byte) []byte {
	data := binary.AppendUvarint(nil, uint64(field)<<3|2)
	return append(binary.AppendUvarint(data, uint64(len(value))), value...)
}

// protoFields returns the last value of each field; varints become decimal text.
func protoFields(data []byte) map[int][]byte {
	fields := map[int][]byte{}
	for len(data) > 0 {
		tag, size := binary.Uvarint(data)
		if size <= 0 {
			return fields
		}
		data = data[size:]
		field := int(tag >> 3)
		switch tag & 7 {
		case 0:
			value, size := binary.Uvarint(data)
			if size <= 0 {
				return fields
			}
			fields[field] = strconv.AppendUint(nil, value, 10)
			data = data[size:]
		case 2:
			length, size := binary.Uvarint(data)
			if size <= 0 || uint64(len(data)-size) < length {
				return fields
			}
			fields[field] = data[size : size+int(length)]
			data = data[size+int(length):]
		case 1, 5:
			width := 8
			if tag&7 == 5 {
				width = 4
			}
			if len(data) < width {
				return fields
			}
			data = data[width:]
		default:
			return fields
		}
	}
	return fields
}

func sessionDescription(kind, sdp string) []byte {
	return append(protoBytes(1, []byte(kind)), protoBytes(2, []byte(sdp))...)
}

type liveKitSignaling struct {
	api             *webrtc.API
	address, secret string
	mu              sync.Mutex
	sessions        []*liveKitSession
	publisher       *webrtc.PeerConnection
}

// liveKitSession is one participant's signal connection.
type liveKitSession struct {
	socket  *websocket.Conn
	writeMu sync.Mutex
}

func (s *liveKitSession) send(field int, value []byte) error {
	return s.write(protoBytes(field, value))
}

func (s *liveKitSession) write(data []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return websocket.Message.Send(s.socket, data)
}

func (l *liveKitSignaling) dial(identity string) (*liveKitSession, error) {
	now := time.Now().Unix()
	unsigned := encodeJSON(map[string]any{"alg": "HS256", "typ": "JWT"}) + "." + encodeJSON(map[string]any{
		"iss": liveKitIssuer, "sub": identity, "nbf": now - 5, "exp": now + int64(tokenLifetime.Seconds()),
		"video": map[string]any{"roomJoin": true, "room": experimentRoom, "canPublish": true, "canSubscribe": true},
	})
	query := url.Values{
		"protocol": {"9"}, "auto_subscribe": {"1"}, "sdk": {"go"}, "version": {"2.0.0"},
		"access_token": {unsigned + "." + sign(l.secret, unsigned)},
	}
	socket, err := websocket.Dial("ws://"+l.address+"/rtc?"+query.Encode(), "", "http://"+l.address)
	if err != nil {
		return nil, errors.New("LiveKit signal connection failed") // the URL holds a token; do not print it
	}
	socket.PayloadType = websocket.BinaryFrame
	session := &liveKitSession{socket: socket}
	l.mu.Lock()
	l.sessions = append(l.sessions, session)
	l.mu.Unlock()
	go func() {
		for {
			time.Sleep(5 * time.Second)
			if session.write(protoVarint(requestPing, uint64(time.Now().UnixMilli()))) != nil {
				return
			}
		}
	}()
	return session, nil
}

// receive handles server messages until the socket closes. LiveKit offers on a
// subscriber peer and answers on the publisher peer.
func (l *liveKitSignaling) receive(session *liveKitSession, publisher, subscriber *webrtc.PeerConnection, published func()) {
	peers := [2]*webrtc.PeerConnection{publisher, subscriber}
	var pending [2][]webrtc.ICECandidateInit
	apply := func(target int, description webrtc.SessionDescription) bool {
		if peers[target] == nil || peers[target].SetRemoteDescription(description) != nil {
			return false
		}
		for _, candidate := range pending[target] {
			_ = peers[target].AddICECandidate(candidate)
		}
		pending[target] = nil
		return true
	}
	for {
		var data []byte
		if websocket.Message.Receive(session.socket, &data) != nil {
			return
		}
		message := protoFields(data)
		if offer, ok := message[responseOffer]; ok && apply(1, webrtc.SessionDescription{
			Type: webrtc.SDPTypeOffer, SDP: string(protoFields(offer)[2]),
		}) {
			answer, err := subscriber.CreateAnswer(nil)
			if err != nil {
				return
			}
			gathered := webrtc.GatheringCompletePromise(subscriber)
			if subscriber.SetLocalDescription(answer) != nil {
				return
			}
			<-gathered
			if session.send(requestAnswer, sessionDescription("answer", subscriber.LocalDescription().SDP)) != nil {
				return
			}
		}
		if answer, ok := message[responseAnswer]; ok {
			apply(0, webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: string(protoFields(answer)[2])})
		}
		if trickle, ok := message[responseTrickle]; ok {
			fields := protoFields(trickle)
			target := 0
			if string(fields[2]) == "1" {
				target = 1
			}
			var candidate webrtc.ICECandidateInit
			if json.Unmarshal(fields[1], &candidate) != nil || peers[target] == nil {
				continue
			}
			if peers[target].RemoteDescription() == nil {
				pending[target] = append(pending[target], candidate)
			} else {
				_ = peers[target].AddICECandidate(candidate)
			}
		}
		if _, ok := message[responseTrackPublic]; ok && published != nil {
			published()
			published = nil
		}
	}
}

func (l *liveKitSignaling) publish(track *webrtc.TrackLocalStaticRTP) error {
	session, err := l.dial("publisher")
	if err != nil {
		return err
	}
	peer, err := l.api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return err
	}
	l.publisher = peer
	acknowledged := make(chan struct{})
	go l.receive(session, peer, nil, func() { close(acknowledged) })
	// AddTrackRequest: client ID, name, video, 1280x720, camera source.
	request := append(protoBytes(1, []byte("clip")), protoBytes(2, []byte("camera"))...)
	for _, field := range [][2]uint64{{3, 1}, {4, 1280}, {5, 720}, {9, 1}} {
		request = append(request, protoVarint(int(field[0]), field[1])...)
	}
	if err := session.send(requestAddTrack, request); err != nil {
		return err
	}
	select {
	case <-acknowledged:
	case <-time.After(connectTimeout):
		return errors.New("LiveKit did not acknowledge the track")
	}
	if _, err := peer.AddTransceiverFromTrack(track, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly}); err != nil {
		return err
	}
	return waitConnected(peer, func() error {
		offer, err := gatherOffer(peer)
		if err != nil {
			return err
		}
		return session.send(requestOffer, sessionDescription("offer", offer))
	})
}

func (l *liveKitSignaling) subscribe(identity string, v *viewer, onTrack func(*webrtc.TrackRemote, *webrtc.RTPReceiver)) error {
	peer, err := l.api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return err
	}
	v.peer = peer
	peer.OnTrack(onTrack)
	return waitConnected(peer, func() error {
		session, err := l.dial(identity)
		if err != nil {
			return err
		}
		go l.receive(session, nil, peer, nil)
		return nil
	})
}

func (l *liveKitSignaling) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, session := range l.sessions {
		_ = session.socket.Close()
	}
	if l.publisher != nil {
		_ = l.publisher.Close()
	}
}
