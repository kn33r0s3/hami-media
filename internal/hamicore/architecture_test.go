package hamicore

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCoreDeliveryArchitectureReconstructsSourcePathAndKeepsEvidenceBoundaries(t *testing.T) {
	root := t.TempDir()
	sourcePath := filepath.Join(root, "delivery_test.go")
	source := `package fixture

type Track struct{}
func (*Track) ReadRTP() {}

type DownTrack struct{}
func (*DownTrack) WriteRTP() {}

type Subscription struct {
	rtpQueue chan int
	downTrack *DownTrack
}

func (s *Subscription) enqueue() {
	s.rtpQueue <- 1
}

func (s *Subscription) write() {
	s.downTrack.WriteRTP()
}

type Router struct {
	subscribers []*Subscription
}

func (r *Router) forwardTrack(s *Subscription, track *Track) {
	track.ReadRTP()
	for range r.subscribers {
		r.enqueueRTP(s)
	}
}

func (r *Router) enqueueRTP(s *Subscription) {
	s.enqueue()
}

func (r *Router) nackWorker(s *Subscription) {
	<-s.rtpQueue
	r.forwardQueuedRTP(s)
}

func (r *Router) forwardQueuedRTP(s *Subscription) {
	s.write()
}
`
	if err := os.WriteFile(sourcePath, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	inventory, functions, err := inspectCoreRepository(context.Background(), root)
	if err != nil {
		t.Fatalf("inspect fixture repository: %v", err)
	}
	store := filepath.Join(t.TempDir(), "knowledge.jsonl")
	observationEvent, err := appendCoreEvent(store, "sfu_observation", "test/v1", coreSFUObservation{
		Subscribers:              3,
		RTPIngressPayloadBytes:   10_000,
		RTPForwardedPayloadBytes: 28_000,
	})
	if err != nil {
		t.Fatal(err)
	}
	events, err := readCoreLedger(store)
	if err != nil {
		t.Fatal(err)
	}
	model, err := buildCoreDeliveryArchitecture(inventory, functions, "inventory-event", events)
	if err != nil {
		t.Fatalf("reconstruct source delivery path: %v", err)
	}
	if model.RuntimeEvidence.Status != "aggregate_runtime_observation" ||
		model.RuntimeEvidence.EventID != observationEvent.EventID ||
		model.RuntimeEvidence.EvidenceClass != coreEvidenceTest ||
		!model.RuntimeEvidence.AggregateScopeOnly {
		t.Fatalf("runtime evidence boundary = %+v", model.RuntimeEvidence)
	}
	if len(model.Paths) == 0 {
		t.Fatalf("no packet read-to-write source path reconstructed; nodes=%+v edges=%+v", model.Nodes, model.Edges)
	}
	path := model.Paths[0]
	if path.Status != "source_static_path_not_runtime_confirmed" ||
		path.EvidenceClass != coreEvidenceTest {
		t.Fatalf("path was promoted beyond fixture evidence: %+v", path)
	}
	for _, name := range []string{
		"Router.forwardTrack", "Router.enqueueRTP", "Subscription.enqueue",
		"Router.nackWorker", "Router.forwardQueuedRTP", "Subscription.write",
	} {
		if !containsString(path.FunctionNames, name) {
			t.Errorf("reconstructed path omitted %s: %v", name, path.FunctionNames)
		}
	}
	if !strings.Contains(strings.Join(model.Limitations, " "), "not evidence that the path executed") {
		t.Fatalf("model omitted its execution limitation: %v", model.Limitations)
	}
	if len(model.Alternatives) != 0 {
		t.Fatalf("test-only source was promoted to candidate-generating evidence: %+v", model.Alternatives)
	}
	realEvidenceModel := model
	realEvidenceModel.Nodes = append([]coreArchitectureNode(nil), model.Nodes...)
	for index := range realEvidenceModel.Nodes {
		realEvidenceModel.Nodes[index].Class = coreEvidenceReal
	}
	realEvidenceModel.Paths = append([]coreArchitecturePath(nil), model.Paths...)
	realEvidenceModel.Paths[0].EvidenceClass = coreEvidenceReal
	alternatives := coreArchitectureAlternatives(realEvidenceModel)
	if len(alternatives) < 2 {
		t.Fatalf("real source graph did not produce structurally distinct hypotheses: %+v", alternatives)
	}
	for _, alternative := range alternatives {
		if alternative.Class != coreEvidenceHypothesis ||
			alternative.PriorArtStatus != "not_searched" ||
			alternative.NoveltyStatus != "unknown" ||
			alternative.ExecutionStatus != "blocked_until_prior_art_and_experiment_review" ||
			len(alternative.PriorArtSearchQueries) == 0 {
			t.Errorf("candidate was promoted without prior-art review: %+v", alternative)
		}
	}

	firstEvent, err := persistCoreDeliveryArchitecture(store, model, events)
	if err != nil {
		t.Fatalf("persist architecture model: %v", err)
	}
	events, err = readCoreLedger(store)
	if err != nil {
		t.Fatal(err)
	}
	secondEvent, err := persistCoreDeliveryArchitecture(store, model, events)
	if err != nil {
		t.Fatalf("reuse architecture model: %v", err)
	}
	if firstEvent.EventID != secondEvent.EventID || len(events) != 2 {
		t.Fatalf("unchanged source/runtime evidence was appended again: first=%s second=%s events=%d",
			firstEvent.EventID, secondEvent.EventID, len(events))
	}
	var persisted coreDeliveryArchitecture
	if err := json.Unmarshal(firstEvent.Payload, &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.SourceFingerprint != inventory.Fingerprint || len(persisted.Paths) != len(model.Paths) {
		t.Fatalf("persisted architecture differs from the analyzed model: %+v", persisted)
	}
}

func TestCoreDeliveryArchitectureWithoutRuntimeEvidenceStaysSourceOnly(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "empty.go"), []byte("package empty\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	inventory, functions, err := inspectCoreRepository(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	model, err := buildCoreDeliveryArchitecture(inventory, functions, "inventory-event", nil)
	if err != nil {
		t.Fatal(err)
	}
	if model.RuntimeEvidence.Status != "missing" || model.RuntimeEvidence.EventID != "" ||
		len(model.Paths) != 0 || len(model.Alternatives) != 0 {
		t.Fatalf("source-only inventory manufactured runtime or delivery evidence: %+v", model)
	}
}
