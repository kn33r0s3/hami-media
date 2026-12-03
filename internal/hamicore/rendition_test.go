package hamicore

import (
	"reflect"
	"testing"
)

func TestSelectVideoRenditionUsesRequestedOrBestAvailableFallback(t *testing.T) {
	tests := []struct {
		name      string
		preferred string
		available []string
		selected  string
		rationale string
	}{
		{
			name:      "exact preference",
			preferred: "middle",
			available: []string{"base", "middle", "top"},
			selected:  "middle",
			rationale: "selected the explicitly requested available rendition",
		},
		{
			name:      "lower fallback",
			preferred: "top",
			available: []string{"base", "middle"},
			selected:  "middle",
			rationale: "requested rendition is unavailable; selected the highest available rendition that does not exceed the request",
		},
		{
			name:      "only higher rendition",
			preferred: "base",
			available: []string{"middle", "top"},
			selected:  "middle",
			rationale: "requested rendition is unavailable; selected the lowest available rendition",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			decision, err := SelectVideoRendition(test.preferred, test.available)
			if err != nil {
				t.Fatalf("SelectVideoRendition() error = %v", err)
			}
			if decision.SelectedRID != test.selected || decision.Rationale != test.rationale {
				t.Fatalf("decision = %+v, want selected %q and rationale %q",
					decision, test.selected, test.rationale)
			}
			if decision.Version != "hami-core-video-rendition/v1" {
				t.Fatalf("decision version = %q", decision.Version)
			}
			if !reflect.DeepEqual(decision.ObservedInputs[:1], []string{"viewer_reported_preference:" + test.preferred}) {
				t.Fatalf("decision observations = %v", decision.ObservedInputs)
			}
			if len(decision.Unknowns) == 0 {
				t.Fatal("decision omitted unknown viewport and bandwidth conditions")
			}
			if len(decision.EvidenceReferences) != 0 {
				t.Fatalf("decision claims unpersisted evidence references: %v", decision.EvidenceReferences)
			}
		})
	}
}

func TestSelectVideoRenditionRejectsUnknownAndMissingInputs(t *testing.T) {
	for _, test := range []struct {
		preferred string
		available []string
	}{
		{preferred: "ultra", available: []string{"top"}},
		{preferred: "top", available: []string{"0", "1"}},
		{preferred: "top", available: []string{"top", "top"}},
		{preferred: "top"},
	} {
		if _, err := SelectVideoRendition(test.preferred, test.available); err == nil {
			t.Fatalf("SelectVideoRendition(%q, %v) unexpectedly succeeded", test.preferred, test.available)
		}
	}
}
