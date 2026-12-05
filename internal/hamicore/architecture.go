package hamicore

import (
	"encoding/json"
	"go/ast"
	"go/token"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

const coreArchitectureVersion = "hami-core-delivery-architecture/v1"

type coreDeliveryArchitecture struct {
	Version           string                          `json:"version"`
	SourceFingerprint string                          `json:"source_fingerprint"`
	InventoryEventID  string                          `json:"inventory_event_id"`
	ObservedAt        time.Time                       `json:"observed_at_utc"`
	RuntimeEvidence   coreArchitectureRuntimeEvidence `json:"runtime_evidence"`
	Nodes             []coreArchitectureNode          `json:"nodes"`
	Edges             []coreArchitectureEdge          `json:"edges"`
	Paths             []coreArchitecturePath          `json:"paths"`
	Alternatives      []coreArchitectureAlternative   `json:"structural_alternatives"`
	Limitations       []string                        `json:"limitations,omitempty"`
}

type coreArchitectureRuntimeEvidence struct {
	Status                   string            `json:"status"`
	EventID                  string            `json:"event_id,omitempty"`
	ObservedAt               time.Time         `json:"observed_at_utc,omitempty"`
	EvidenceClass            coreEvidenceClass `json:"evidence_class,omitempty"`
	Subscribers              int               `json:"subscribers,omitempty"`
	RTPIngressPayloadBytes   uint64            `json:"rtp_ingress_payload_bytes,omitempty"`
	RTPForwardedPayloadBytes uint64            `json:"rtp_forwarded_payload_bytes,omitempty"`
	AggregateScopeOnly       bool              `json:"aggregate_scope_only"`
	Limitations              []string          `json:"limitations,omitempty"`
}

type coreArchitectureNode struct {
	FunctionID   string            `json:"function_id"`
	Name         string            `json:"name"`
	SourcePath   string            `json:"source_path"`
	SourceSHA256 string            `json:"source_sha256"`
	EvidenceID   string            `json:"evidence_id"`
	Class        coreEvidenceClass `json:"evidence_class"`
	Operations   []string          `json:"source_operations"`
}

type coreArchitectureEdge struct {
	From        string            `json:"from"`
	To          string            `json:"to"`
	Mechanism   string            `json:"mechanism"`
	EvidenceIDs []string          `json:"evidence_ids"`
	Class       coreEvidenceClass `json:"evidence_class"`
	Confidence  float64           `json:"confidence"`
	Provenance  string            `json:"provenance"`
}

type coreArchitecturePath struct {
	ID            string            `json:"id"`
	From          string            `json:"from"`
	To            string            `json:"to"`
	FunctionIDs   []string          `json:"function_ids"`
	FunctionNames []string          `json:"function_names"`
	EvidenceIDs   []string          `json:"evidence_ids"`
	SourceSHA256  map[string]string `json:"source_sha256"`
	Status        string            `json:"status"`
	EvidenceClass coreEvidenceClass `json:"evidence_class"`
	Limitations   []string          `json:"limitations,omitempty"`
}

type coreArchitectureAlternative struct {
	ID                       string            `json:"id"`
	StructuralChange         string            `json:"structural_change"`
	GraphMotif               string            `json:"graph_motif"`
	TriggerEvidenceIDs       []string          `json:"trigger_evidence_ids"`
	PreservedExperience      []string          `json:"preserved_media_contract"`
	DiscriminatingExperiment []string          `json:"discriminating_experiment"`
	PriorArtSearchQueries    []string          `json:"prior_art_search_queries"`
	PriorArtStatus           string            `json:"prior_art_status"`
	NoveltyStatus            string            `json:"novelty_status"`
	ExecutionStatus          string            `json:"execution_status"`
	Class                    coreEvidenceClass `json:"evidence_class"`
	Provenance               string            `json:"provenance"`
}

type coreArchitectureCallEdge struct {
	from      string
	to        string
	mechanism string
}

type coreArchitectureFunction struct {
	source     coreSourceFunction
	operations []string
	sends      map[string]bool
	receives   map[string]bool
}

func buildCoreDeliveryArchitecture(
	inventory coreRepositoryInventory,
	functions []coreSourceFunction,
	inventoryEventID string,
	events []coreLedgerEvent,
) (coreDeliveryArchitecture, error) {
	observation, observationEventID, err := latestCoreSFUObservation(events)
	if err != nil {
		return coreDeliveryArchitecture{}, err
	}
	model := coreDeliveryArchitecture{
		Version:           coreArchitectureVersion,
		SourceFingerprint: inventory.Fingerprint,
		InventoryEventID:  inventoryEventID,
		ObservedAt:        time.Now().UTC(),
		RuntimeEvidence: coreArchitectureRuntimeEvidence{
			Status:             "missing",
			AggregateScopeOnly: true,
			Limitations: []string{
				"No linked SFU runtime observation was present in the recovered ledger.",
				"Source call paths do not prove that a path executed.",
			},
		},
		Nodes:        make([]coreArchitectureNode, 0),
		Edges:        make([]coreArchitectureEdge, 0),
		Paths:        make([]coreArchitecturePath, 0),
		Alternatives: make([]coreArchitectureAlternative, 0),
		Limitations: []string{
			"Call and queue relationships are reconstructed from Go syntax and local type declarations, not compiler SSA or dynamic tracing.",
			"Static call-path reconstruction is not evidence that the path executed.",
			"Aggregate SFU counters cannot attribute CPU, bytes, drops, or delay to individual source functions.",
			"Alternatives are hypotheses. No prior-art search has been performed and no novelty claim is made.",
		},
	}
	if observation != nil {
		model.RuntimeEvidence = coreArchitectureRuntimeEvidence{
			Status:                   "aggregate_runtime_observation",
			EventID:                  observationEventID,
			ObservedAt:               observation.ObservedAt,
			EvidenceClass:            coreArchitectureObservationClass(events, observationEventID),
			Subscribers:              observation.Subscribers,
			RTPIngressPayloadBytes:   observation.RTPIngressPayloadBytes,
			RTPForwardedPayloadBytes: observation.RTPForwardedPayloadBytes,
			AggregateScopeOnly:       true,
			Limitations: []string{
				"These counters are aggregate and are not linked to any individual function or source path.",
				"A single cumulative observation is not a rate or a causal attribution.",
			},
		}
	}

	graphFunctions := make([]coreArchitectureFunction, 0, len(functions))
	byID := make(map[string]*coreArchitectureFunction, len(functions))
	for _, function := range functions {
		item := coreArchitectureFunction{
			source: function, operations: coreArchitectureOperations(function),
			sends: make(map[string]bool), receives: make(map[string]bool),
		}
		coreArchitectureQueueUse(function.Decl, item.sends, item.receives)
		graphFunctions = append(graphFunctions, item)
	}
	for index := range graphFunctions {
		byID[graphFunctions[index].source.ID] = &graphFunctions[index]
	}
	edges := coreArchitectureResolveEdges(graphFunctions)
	if len(edges) == 0 {
		model.Limitations = append(model.Limitations, "No resolvable in-package function or queue handoff edges were found.")
		return model, nil
	}
	paths := coreArchitectureFindPaths(graphFunctions, edges)
	if len(paths) == 0 {
		model.Limitations = append(model.Limitations, "No source-derived path connected a packet-read operation to a packet-write operation.")
		return model, nil
	}
	model.Paths = paths
	nodeIDs := make(map[string]bool)
	edgeIDs := make(map[string]bool)
	for _, path := range paths {
		for _, functionID := range path.FunctionIDs {
			if nodeIDs[functionID] {
				continue
			}
			function := byID[functionID]
			if function == nil {
				continue
			}
			nodeIDs[functionID] = true
			model.Nodes = append(model.Nodes, coreArchitectureNode{
				FunctionID: function.source.ID, Name: function.source.Name,
				SourcePath: function.source.SourcePath, SourceSHA256: function.source.SourceSHA256,
				EvidenceID: function.source.EvidenceID, Class: function.source.Class,
				Operations: append([]string(nil), function.operations...),
			})
		}
		for index := 0; index+1 < len(path.FunctionIDs); index++ {
			from, to := path.FunctionIDs[index], path.FunctionIDs[index+1]
			for _, edge := range edges {
				if edge.from != from || edge.to != to {
					continue
				}
				edgeID := from + "\x00" + to + "\x00" + edge.mechanism
				if edgeIDs[edgeID] {
					continue
				}
				edgeIDs[edgeID] = true
				left, right := byID[from], byID[to]
				if left == nil || right == nil {
					continue
				}
				model.Edges = append(model.Edges, coreArchitectureEdge{
					From: from, To: to, Mechanism: edge.mechanism,
					EvidenceIDs: []string{left.source.EvidenceID, right.source.EvidenceID},
					Class:       coreArchitectureCombinedClass(left.source.Class, right.source.Class),
					Confidence:  0.9,
					Provenance:  "static in-package call or matching channel-field analysis; runtime execution not established",
				})
			}
		}
	}
	sort.Slice(model.Nodes, func(i, j int) bool { return model.Nodes[i].FunctionID < model.Nodes[j].FunctionID })
	sort.Slice(model.Edges, func(i, j int) bool {
		if model.Edges[i].From != model.Edges[j].From {
			return model.Edges[i].From < model.Edges[j].From
		}
		if model.Edges[i].To != model.Edges[j].To {
			return model.Edges[i].To < model.Edges[j].To
		}
		return model.Edges[i].Mechanism < model.Edges[j].Mechanism
	})
	model.Alternatives = coreArchitectureAlternatives(model)
	return model, nil
}

func coreArchitectureObservationClass(events []coreLedgerEvent, eventID string) coreEvidenceClass {
	for _, event := range events {
		if event.EventID != eventID {
			continue
		}
		version := strings.ToLower(event.AlgorithmVersion)
		if strings.Contains(version, "test") || strings.Contains(version, "fixture") {
			return coreEvidenceTest
		}
		return coreEvidenceReal
	}
	return coreEvidenceHypothesis
}

func coreArchitectureCombinedClass(left, right coreEvidenceClass) coreEvidenceClass {
	if left == coreEvidenceMock || right == coreEvidenceMock {
		return coreEvidenceMock
	}
	if left == coreEvidenceTest || right == coreEvidenceTest {
		return coreEvidenceTest
	}
	return coreEvidenceReal
}

func coreArchitectureOperations(function coreSourceFunction) []string {
	operations := make(map[string]bool)
	if function.Decl == nil || function.Decl.Body == nil {
		return nil
	}
	ast.Inspect(function.Decl.Body, func(node ast.Node) bool {
		switch value := node.(type) {
		case *ast.RangeStmt:
			if coreArchitectureExpressionMentions(value.X, "subscriber") {
				operations["receiver_fanout"] = true
			}
		case *ast.SendStmt:
			operations["channel_send"] = true
		case *ast.UnaryExpr:
			if value.Op == token.ARROW {
				operations["channel_receive"] = true
			}
		case *ast.CallExpr:
			name := coreCallName(value)
			switch name {
			case "ReadRTP", "ReadRTCP":
				operations["network_or_track_read"] = true
			case "WriteRTP", "WriteRTCP":
				operations["network_or_track_write"] = true
			case "enqueue", "enqueueRTP", "enqueueRTPFromSource", "enqueueNACK":
				operations["enqueue"] = true
			case "Clone", "clone", "copy", "append", "Marshal", "MarshalTo":
				operations["representation_transform"] = true
			case "Lock", "RLock", "TryLock", "TryRLock":
				operations["synchronization"] = true
			}
		}
		return true
	})
	if function.Features.AllocationCount > 0 {
		operations["allocation_syntax"] = true
	}
	result := make([]string, 0, len(operations))
	for operation := range operations {
		result = append(result, operation)
	}
	sort.Strings(result)
	return result
}

func coreArchitectureExpressionMentions(expression ast.Expr, fragment string) bool {
	found := false
	ast.Inspect(expression, func(node ast.Node) bool {
		switch value := node.(type) {
		case *ast.Ident:
			found = found || strings.Contains(strings.ToLower(value.Name), fragment)
		case *ast.SelectorExpr:
			found = found || strings.Contains(strings.ToLower(value.Sel.Name), fragment)
		}
		return !found
	})
	return found
}

func coreArchitectureQueueUse(function *ast.FuncDecl, sends, receives map[string]bool) {
	if function == nil || function.Body == nil {
		return
	}
	aliases := make(map[string]string)
	resolveQueue := func(expression ast.Expr) string {
		switch value := expression.(type) {
		case *ast.SelectorExpr:
			name := strings.ToLower(value.Sel.Name)
			if strings.Contains(name, "queue") || name == "jobs" {
				return value.Sel.Name
			}
			return ""
		case *ast.Ident:
			if field := aliases[value.Name]; field != "" {
				return field
			}
			name := strings.ToLower(value.Name)
			if strings.Contains(name, "queue") || name == "jobs" {
				return value.Name
			}
		}
		return ""
	}
	ast.Inspect(function.Body, func(node ast.Node) bool {
		switch value := node.(type) {
		case *ast.ValueSpec:
			for index, name := range value.Names {
				if index < len(value.Values) {
					if field := resolveQueue(value.Values[index]); field != "" {
						aliases[name.Name] = field
					}
				}
			}
		case *ast.AssignStmt:
			for index, target := range value.Lhs {
				if index < len(value.Rhs) {
					if ident, ok := target.(*ast.Ident); ok {
						if field := resolveQueue(value.Rhs[index]); field != "" {
							aliases[ident.Name] = field
						}
					}
				}
			}
		case *ast.SendStmt:
			if field := resolveQueue(value.Chan); field != "" {
				sends[field] = true
			}
		case *ast.UnaryExpr:
			if value.Op == token.ARROW {
				if field := resolveQueue(value.X); field != "" {
					receives[field] = true
				}
			}
		}
		return true
	})
}

func coreArchitectureResolveEdges(functions []coreArchitectureFunction) []coreArchitectureCallEdge {
	type packageFunctions struct {
		topLevel map[string][]string
		methods  map[string][]string
	}
	packages := make(map[string]*packageFunctions)
	for _, function := range functions {
		path := filepath.ToSlash(filepath.Dir(function.source.SourcePath))
		key := path + ":" + function.source.Package
		if packages[key] == nil {
			packages[key] = &packageFunctions{
				topLevel: make(map[string][]string),
				methods:  make(map[string][]string),
			}
		}
		if receiver, method, ok := strings.Cut(function.source.Name, "."); ok {
			packages[key].methods[receiver+"."+method] = append(
				packages[key].methods[receiver+"."+method], function.source.ID,
			)
		} else {
			packages[key].topLevel[function.source.Name] = append(
				packages[key].topLevel[function.source.Name], function.source.ID,
			)
		}
	}
	var edges []coreArchitectureCallEdge
	edgeKeys := make(map[string]bool)
	addEdge := func(from, to, mechanism string) {
		key := from + "\x00" + to + "\x00" + mechanism
		if from == "" || to == "" || edgeKeys[key] {
			return
		}
		edgeKeys[key] = true
		edges = append(edges, coreArchitectureCallEdge{from: from, to: to, mechanism: mechanism})
	}
	for _, function := range functions {
		source := function.source
		path := filepath.ToSlash(filepath.Dir(source.SourcePath))
		pkg := packages[path+":"+source.Package]
		if source.Decl == nil || source.Decl.Body == nil || pkg == nil {
			continue
		}
		variables := coreArchitectureVariableTypes(source.Decl)
		ast.Inspect(source.Decl.Body, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			switch target := call.Fun.(type) {
			case *ast.Ident:
				candidates := pkg.topLevel[target.Name]
				if len(candidates) == 1 {
					addEdge(source.ID, candidates[0], "direct_call")
				}
			case *ast.SelectorExpr:
				receiver, ok := target.X.(*ast.Ident)
				if !ok {
					return true
				}
				receiverType := variables[receiver.Name]
				if receiverType == "" {
					return true
				}
				candidates := pkg.methods[receiverType+"."+target.Sel.Name]
				if len(candidates) == 1 {
					addEdge(source.ID, candidates[0], "typed_method_call")
				}
			}
			return true
		})
	}
	for _, sender := range functions {
		for queue := range sender.sends {
			for _, receiver := range functions {
				if sender.source.ID == receiver.source.ID || !receiver.receives[queue] {
					continue
				}
				addEdge(sender.source.ID, receiver.source.ID, "matching_channel_field:"+queue)
			}
		}
	}
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].from != edges[j].from {
			return edges[i].from < edges[j].from
		}
		if edges[i].to != edges[j].to {
			return edges[i].to < edges[j].to
		}
		return edges[i].mechanism < edges[j].mechanism
	})
	return edges
}

func coreArchitectureVariableTypes(function *ast.FuncDecl) map[string]string {
	variables := make(map[string]string)
	addFields := func(fields *ast.FieldList) {
		if fields == nil {
			return
		}
		for _, field := range fields.List {
			typeName := coreArchitectureTypeName(field.Type)
			if typeName == "" {
				continue
			}
			for _, name := range field.Names {
				variables[name.Name] = typeName
			}
		}
	}
	addFields(function.Recv)
	addFields(function.Type.Params)
	return variables
}

func coreArchitectureTypeName(expression ast.Expr) string {
	switch value := expression.(type) {
	case *ast.StarExpr:
		return coreArchitectureTypeName(value.X)
	case *ast.Ident:
		return value.Name
	case *ast.IndexExpr:
		return coreArchitectureTypeName(value.X)
	case *ast.IndexListExpr:
		return coreArchitectureTypeName(value.X)
	case *ast.ParenExpr:
		return coreArchitectureTypeName(value.X)
	}
	return ""
}

func coreArchitectureFindPaths(
	functions []coreArchitectureFunction,
	edges []coreArchitectureCallEdge,
) []coreArchitecturePath {
	byID := make(map[string]coreArchitectureFunction, len(functions))
	adjacency := make(map[string][]coreArchitectureCallEdge)
	for _, function := range functions {
		byID[function.source.ID] = function
	}
	for _, edge := range edges {
		adjacency[edge.from] = append(adjacency[edge.from], edge)
	}
	var starts, sinks []string
	for _, function := range functions {
		operations := function.operations
		if slices.Contains(operations, "network_or_track_read") {
			starts = append(starts, function.source.ID)
		}
		if slices.Contains(operations, "network_or_track_write") {
			sinks = append(sinks, function.source.ID)
		}
	}
	sort.Strings(starts)
	sort.Strings(sinks)
	var paths []coreArchitecturePath
	for _, start := range starts {
		for _, sink := range sinks {
			pathIDs := coreArchitectureShortestPath(start, sink, adjacency)
			if len(pathIDs) < 2 {
				continue
			}
			path := coreArchitecturePath{
				From: start, To: sink, FunctionIDs: pathIDs,
				Status: "source_static_path_not_runtime_confirmed",
				Limitations: []string{
					"Static call and channel-field relationships do not prove runtime execution or packet identity.",
				},
				SourceSHA256: make(map[string]string),
			}
			path.EvidenceClass = coreEvidenceReal
			for _, functionID := range pathIDs {
				function := byID[functionID].source
				path.FunctionNames = append(path.FunctionNames, function.Name)
				path.EvidenceIDs = appendUniqueString(path.EvidenceIDs, function.EvidenceID)
				path.SourceSHA256[function.SourcePath] = function.SourceSHA256
				path.EvidenceClass = coreArchitectureCombinedClass(path.EvidenceClass, function.Class)
			}
			path.ID = coreKnowledgeID(
				"delivery_path", strings.Join(pathIDs, "\x00"), "", "source",
			)
			paths = append(paths, path)
			if len(paths) >= 32 {
				return paths
			}
		}
	}
	return paths
}

func coreArchitectureShortestPath(
	start, target string,
	adjacency map[string][]coreArchitectureCallEdge,
) []string {
	if start == target {
		return nil
	}
	type queuedPath struct {
		id   string
		path []string
	}
	queue := []queuedPath{{id: start, path: []string{start}}}
	seen := map[string]bool{start: true}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if len(current.path) >= 64 {
			continue
		}
		for _, edge := range adjacency[current.id] {
			if seen[edge.to] {
				continue
			}
			next := append(append([]string(nil), current.path...), edge.to)
			if edge.to == target {
				return next
			}
			seen[edge.to] = true
			queue = append(queue, queuedPath{id: edge.to, path: next})
		}
	}
	return nil
}

func coreArchitectureAlternatives(model coreDeliveryArchitecture) []coreArchitectureAlternative {
	hasFanout, hasQueue := false, false
	var evidenceIDs []string
	realPathNodes := make(map[string]bool)
	for _, path := range model.Paths {
		if path.EvidenceClass != coreEvidenceReal {
			continue
		}
		for _, functionID := range path.FunctionIDs {
			realPathNodes[functionID] = true
		}
	}
	for _, node := range model.Nodes {
		if !realPathNodes[node.FunctionID] {
			continue
		}
		hasFanout = hasFanout || slices.Contains(node.Operations, "receiver_fanout")
		hasQueue = hasQueue || slices.Contains(node.Operations, "channel_send") ||
			slices.Contains(node.Operations, "channel_receive")
		evidenceIDs = appendUniqueString(evidenceIDs, node.EvidenceID)
	}
	var alternatives []coreArchitectureAlternative
	appendAlternative := func(kind, motif, structuralChange string, queries []string) {
		id := coreKnowledgeID("structural_alternative", model.SourceFingerprint, kind, coreArchitectureVersion)
		alternatives = append(alternatives, coreArchitectureAlternative{
			ID: id, StructuralChange: structuralChange, GraphMotif: motif,
			TriggerEvidenceIDs: append([]string(nil), evidenceIDs...),
			PreservedExperience: []string{
				"Same encoded media and authorized receiver set.",
				"Same receiver-visible quality, continuity, and security contract.",
			},
			DiscriminatingExperiment: []string{
				"Use matched publisher, encoded input, receiver set, duration, and host conditions.",
				"Measure total process CPU and network bytes alongside per-receiver frames, loss, repair, and p95/p99 latency.",
				"Reject the candidate if receiver experience fails the preregistered equivalence gate.",
			},
			PriorArtSearchQueries: queries,
			PriorArtStatus:        "not_searched",
			NoveltyStatus:         "unknown",
			ExecutionStatus:       "blocked_until_prior_art_and_experiment_review",
			Class:                 coreEvidenceHypothesis,
			Provenance:            "generated from source-derived delivery-graph motifs; no performance or novelty evidence",
		})
	}
	if hasFanout {
		appendAlternative(
			"replication-boundary",
			"receiver_fanout",
			"Relocate the replication boundary to a different graph layer while preserving the same receiver-visible media contract.",
			[]string{
				"real-time media delivery replication boundary edge relay multicast unicast prior art",
				"one-to-many media distribution architecture receiver quality repair",
			},
		)
	}
	if hasQueue {
		appendAlternative(
			"representation-lifetime",
			"bounded_queue_handoff",
			"Change where packet representation ownership or materialization occurs across the discovered queue handoff, without assuming the existing copy strategy is wasteful.",
			[]string{
				"real-time media packet representation ownership queue fanout copy avoidance prior art",
				"immutable packet buffer sharing per receiver transport adaptation",
			},
		)
	}
	return alternatives
}

func persistCoreDeliveryArchitecture(
	store string,
	model coreDeliveryArchitecture,
	events []coreLedgerEvent,
) (coreLedgerEvent, error) {
	for index := len(events) - 1; index >= 0; index-- {
		event := events[index]
		if event.EventType != "architecture_model" {
			continue
		}
		var prior coreDeliveryArchitecture
		if err := json.Unmarshal(event.Payload, &prior); err != nil {
			return coreLedgerEvent{}, err
		}
		if prior.SourceFingerprint == model.SourceFingerprint &&
			prior.RuntimeEvidence.EventID == model.RuntimeEvidence.EventID {
			return event, nil
		}
	}
	return appendCoreEvent(store, "architecture_model", coreArchitectureVersion, model)
}
