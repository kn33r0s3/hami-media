package main

import (
	"net"
	"reflect"
	"testing"
)

func TestServeICEPeerSettingsDefaultsToLoopback(t *testing.T) {
	settings, mux, err := serveICEPeerSettings(serveICEConfig{})
	if err != nil {
		t.Fatalf("serveICEPeerSettings default: %v", err)
	}
	if mux != nil {
		t.Fatal("loopback-only serve settings unexpectedly created a public mux")
	}
	_ = settings
}

func TestServeICEPeerSettingsRequiresValidPublicPortRange(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  serveICEConfig
	}{
		{name: "missing range", cfg: serveICEConfig{advertisedIP: net.ParseIP("203.0.113.10")}},
		{name: "loopback address", cfg: serveICEConfig{advertisedIP: net.ParseIP("127.0.0.1"), portMin: 40000, portMax: 45000}},
		{name: "reversed range", cfg: serveICEConfig{advertisedIP: net.ParseIP("203.0.113.10"), portMin: 45000, portMax: 40000}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateServeICEConfig(tc.cfg); err == nil {
				t.Fatal("invalid public ICE config accepted")
			}
		})
	}
}

func TestServeICEPeerSettingsAcceptsPublicMapping(t *testing.T) {
	cfg := serveICEConfig{advertisedIP: net.ParseIP("203.0.113.10"), portMin: 40000, portMax: 45000}
	if err := validateServeICEConfig(cfg); err != nil {
		t.Fatalf("validate public ICE config: %v", err)
	}
	settings, mux, err := serveICEPeerSettings(cfg)
	if err != nil {
		t.Fatalf("serveICEPeerSettings public: %v", err)
	}
	if mux != nil {
		_ = mux.Close()
	}
	_ = settings
}
func TestPublisherMediaTracksReturnsSortedUniqueTracks(t *testing.T) {
	router := &sfuRouter{
		tracks: map[sfuTrackKey]*sfuPublishedTrack{
			{PublisherID: "publisher-1", TrackID: "video", Layer: "0"}: {kind: "video"},
			{PublisherID: "publisher-1", TrackID: "video", Layer: "1"}: {kind: "video"},
			{PublisherID: "publisher-1", TrackID: "audio"}:             {kind: "audio"},
			{PublisherID: "publisher-2", TrackID: "other-video"}:       {kind: "video"},
			{PublisherID: "publisher-1", TrackID: "unknown"}:           {kind: "data"},
		},
	}
	got := publisherMediaTracks(router, "publisher-1")
	want := []serveMediaTrack{{ID: "audio", Kind: "audio"}, {ID: "video", Kind: "video"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("publisherMediaTracks() = %#v, want %#v", got, want)
	}
}

func TestRemoteViewerRequestSubscriberID(t *testing.T) {
	tests := []struct {
		name string
		req  m7hRemoteViewerRequest
		want string
	}{
		{name: "defaults to viewer identity", req: m7hRemoteViewerRequest{ViewerID: " viewer-1 "}, want: "viewer-1"},
		{name: "uses unique subscriber identity", req: m7hRemoteViewerRequest{ViewerID: "viewer-1", SubscriberID: " viewer-1-streamer-1 "}, want: "viewer-1-streamer-1"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := test.req.subscriberID(); got != test.want {
				t.Fatalf("subscriberID() = %q, want %q", got, test.want)
			}
		})
	}
}
