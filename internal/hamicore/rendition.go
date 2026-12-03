package hamicore

import (
	"errors"
	"fmt"
)

type VideoRenditionSelection struct {
	Version            string   `json:"version"`
	RequestedRID       string   `json:"requested_rid"`
	SelectedRID        string   `json:"selected_rid"`
	Rationale          string   `json:"rationale"`
	ObservedInputs     []string `json:"observed_inputs"`
	EvidenceReferences []string `json:"evidence_references,omitempty"`
	Unknowns           []string `json:"unknowns,omitempty"`
}

func SelectVideoRendition(preferredRID string, availableRIDs []string) (VideoRenditionSelection, error) {
	if preferredRID != "base" && preferredRID != "middle" && preferredRID != "top" {
		return VideoRenditionSelection{}, fmt.Errorf("unsupported preferred video rendition %q", preferredRID)
	}
	if len(availableRIDs) == 0 {
		return VideoRenditionSelection{}, errors.New("no video renditions are available")
	}

	ranks := map[string]int{"base": 0, "middle": 1, "top": 2}
	available := make(map[string]struct{}, len(availableRIDs))
	for _, rid := range availableRIDs {
		if _, known := ranks[rid]; !known {
			return VideoRenditionSelection{}, fmt.Errorf("cannot select unknown publisher RID %q", rid)
		}
		if _, duplicate := available[rid]; duplicate {
			return VideoRenditionSelection{}, fmt.Errorf("publisher RID %q is duplicated", rid)
		}
		available[rid] = struct{}{}
	}

	selected := preferredRID
	rationale := "selected the explicitly requested available rendition"
	if _, exists := available[selected]; !exists {
		preferredRank := ranks[preferredRID]
		selected = ""
		selectedRank := -1
		for rid := range available {
			rank := ranks[rid]
			if rank <= preferredRank && rank > selectedRank {
				selected = rid
				selectedRank = rank
			}
		}
		if selected == "" {
			for rid := range available {
				if selected == "" || ranks[rid] < ranks[selected] {
					selected = rid
				}
			}
			rationale = "requested rendition is unavailable; selected the lowest available rendition"
		} else {
			rationale = "requested rendition is unavailable; selected the highest available rendition that does not exceed the request"
		}
	}

	observedInputs := []string{"viewer_reported_preference:" + preferredRID}
	for _, rid := range availableRIDs {
		observedInputs = append(observedInputs, "router_registered_rid:"+rid)
	}
	return VideoRenditionSelection{
		Version:            "hami-core-video-rendition/v1",
		RequestedRID:       preferredRID,
		SelectedRID:        selected,
		Rationale:          rationale,
		ObservedInputs:     observedInputs,
		Unknowns: []string{
			"viewport dimensions and receive-bandwidth capacity were not supplied to this decision",
			"selection observations are not linked to persisted ledger events",
		},
	}, nil
}
