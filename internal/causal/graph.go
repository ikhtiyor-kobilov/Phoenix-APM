package causal

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/phoenix-io/phoenix/internal/model"
)

// The causal graph.
//
// A dependency graph says who calls whom. That is a fact about the system, not
// about the incident: during an outage every edge in it still exists and only
// a handful of them carried the failure. This graph is over *events* and is
// bounded in time, so it can say that this saturation caused that timeout at
// 10:42:08 and not merely that the two services are connected.
//
// The distinction the whole design turns on is caused versus correlated_with.
// Two things that moved together during one outage are correlated; one caused
// the other only when there is also a path along which causation could travel
// and a request that actually travelled it. An engine that blurs the two
// confidently blames whatever is noisiest, which is the gateway, every time.

// GraphOptions configures graph construction.
type GraphOptions struct {
	// Topology is the observed call graph. Without it every edge degrades to
	// correlated_with, which is the correct answer rather than a broken one.
	Topology model.Topology
	// Propagation is how long a failure may take to reach the next service and
	// still be the same failure. Two minutes covers a client timeout plus its
	// retries; beyond it, two events are two problems.
	Propagation time.Duration
	// MaxEdges bounds the graph. A cascade with four hundred events would
	// otherwise produce eighty thousand edges, none of which anybody reads.
	MaxEdges int
}

const (
	defaultPropagation = 2 * time.Minute
	defaultMaxEdges    = 500
)

func (o GraphOptions) withDefaults() GraphOptions {
	if o.Propagation <= 0 {
		o.Propagation = defaultPropagation
	}
	if o.MaxEdges <= 0 {
		o.MaxEdges = defaultMaxEdges
	}
	return o
}

// The confidence terms. They sum to one, so a confidence is directly readable
// as the fraction of the available evidence an edge has.
const (
	confidenceStructure = 0.35 // a dependency path exists
	confidenceTrace     = 0.30 // a request went along it
	confidenceTiming    = 0.20 // the gap is short
	confidenceFailure   = 0.15 // both ends are failures rather than context
)

// BuildGraph links the events of one incident.
func BuildGraph(events []model.SignalEvent, opts GraphOptions) model.CausalGraph {
	opts = opts.withDefaults()

	ordered := make([]model.SignalEvent, len(events))
	copy(ordered, events)
	sort.SliceStable(ordered, func(i, j int) bool {
		if a, b := ordered[i].FailedAt(), ordered[j].FailedAt(); !a.Equal(b) {
			return a.Before(b)
		}
		return ordered[i].ID < ordered[j].ID
	})

	reach := callReach(opts.Topology)
	calls := make(map[[2]string]bool, len(opts.Topology.Edges))
	for _, edge := range opts.Topology.Edges {
		calls[[2]string{edge.Client, edge.Server}] = true
	}

	// The first links in time, up to the limit, and beside them the best one
	// for every call a failure travelled along. In a storm the first few
	// requests alone fill the limit; without the second set, a hundred
	// services that failed for one reason would look like a hundred reasons.
	var first []link
	best := map[[2]string]link{}

	// Only pairs inside the propagation window are considered, which is what
	// keeps this linear in practice: the inner loop stops as soon as the gap
	// is too wide, and the events are sorted.
	for i := range ordered {
		for j := i + 1; j < len(ordered); j++ {
			delta := ordered[j].FailedAt().Sub(ordered[i].FailedAt())
			if delta > opts.Propagation {
				break
			}
			found, ok := classify(ordered[i], ordered[j], delta, reach, opts)
			if !ok {
				continue
			}
			if len(first) < opts.MaxEdges {
				first = append(first, found)
			}
			pair := [2]string{found.edge.TargetComponent, found.edge.SourceComponent}
			if !found.edge.Type.Causal() || pair[0] == pair[1] || !calls[pair] {
				continue
			}
			if held, ok := best[pair]; !ok || found.edge.Confidence > held.edge.Confidence {
				best[pair] = found
			}
		}
	}

	edges := make([]model.CausalEdge, 0, len(first))
	kept := make(map[[2]string]bool, len(first))
	keep := func(l link) {
		if id := [2]string{l.edge.Source, l.edge.Target}; !kept[id] {
			kept[id] = true
			l.edge.Explanation = explainEdge(l.source, l.target, l.edge.Type, l.delta, l.path, l.trace)
			edges = append(edges, l.edge)
		}
	}
	for _, l := range first {
		keep(l)
	}
	pairs := make([][2]string, 0, len(best))
	for pair := range best {
		pairs = append(pairs, pair)
	}
	sort.Slice(pairs, func(i, j int) bool {
		return pairs[i][0] < pairs[j][0] || (pairs[i][0] == pairs[j][0] && pairs[i][1] < pairs[j][1])
	})
	for _, pair := range pairs {
		keep(best[pair])
	}

	graph := model.CausalGraph{Events: ordered, Edges: edges}
	graph.Chain, graph.ChainLabels = chainOf(ordered, edges)
	return graph
}

// link is an edge before its sentence is written: a storm classifies hundreds
// of thousands of pairs and keeps a few hundred.
type link struct {
	edge           model.CausalEdge
	source, target model.SignalEvent
	delta          time.Duration
	path, trace    bool
}

// classify decides what, if anything, links two events.
//
// The order of the cases is the design: the strongest claim is tested first,
// and an edge only earns `caused` when every one of the four facts holds.
func classify(
	source, target model.SignalEvent,
	delta time.Duration,
	reach map[string]map[string]struct{},
	opts GraphOptions,
) (link, bool) {
	from, to := source.Component(), target.Component()
	if from == "" || to == "" {
		return link{}, false
	}

	sharedTrace := source.TraceID != "" && source.TraceID == target.TraceID

	// Inside one request the calls say which way the failure went, and they
	// outrank the clocks: two hosts disagree by milliseconds, and a caller
	// that gave up waiting fails before the thing it was waiting for.
	timing := 1 - float64(delta)/float64(opts.Propagation)
	if _, calls := reach[from][to]; sharedTrace && calls {
		if _, back := reach[to][from]; !back {
			source, target, from, to = target, source, to, from
			delta, timing = 0, 0
		}
	}

	// Causation runs from the callee to the caller: the target has to be able
	// to reach the source, not the other way round. A component explains its
	// own later failure trivially, which is why equality counts as a path.
	_, structural := reach[to][from]
	sameComponent := from == to
	path := structural || sameComponent

	bothFail := source.Type.IsFailure() && target.Type.IsFailure()
	inWindow := delta >= 0 && delta <= opts.Propagation

	var (
		relationship model.Relationship
		evidence     int
		confidence   float64
	)
	if path {
		evidence++
		confidence += confidenceStructure
	}
	if sharedTrace {
		evidence++
		confidence += confidenceTrace
	}
	if inWindow {
		evidence++
		// Nearer in time is better, linearly, so a failure that reached the
		// next service in two seconds outranks one that took ninety.
		confidence += confidenceTiming * timing
	}
	if bothFail {
		evidence++
		confidence += confidenceFailure
	}

	switch {
	case path && sharedTrace && inWindow && bothFail:
		// All four: a request went from the failing caller into the failing
		// callee inside the propagation window. This is the only shape that
		// earns the word.
		relationship = model.RelCaused
	case path && inWindow && bothFail:
		// The structure and the timing agree but no single request ties them.
		// The failure propagated; which request carried it is unknown.
		relationship = model.RelPropagatedTo
	case path && inWindow && target.Type == model.EventDeployment:
		// A deploy after a failure on something it depends on is not caused by
		// it; the edge exists so the timeline can draw the pair.
		relationship = model.RelPreceded
	case sameComponent && inWindow && isAmplifier(target):
		// Retries and rising traffic on a component that is already failing
		// make it worse without having caused it.
		relationship = model.RelAmplifiedBy
	case path && isBlocking(source) && inWindow:
		// A saturated pool does not slow its callers down: it stops them.
		relationship = model.RelBlockedBy
	case path && !inWindow:
		relationship = model.RelDependsOn
	case sharedTrace && inWindow:
		// One request touched both and no path was observed between them,
		// which happens when the window missed the edge. Order is all there is.
		relationship = model.RelPreceded
	case inWindow && sameFamily(source, target):
		// Two components with no structural relationship whose signals moved
		// together. This is the honest label, and it earns nothing in the
		// root-cause scoring.
		relationship = model.RelCorrelated
	default:
		return link{}, false
	}

	return link{
		edge: model.CausalEdge{
			Source:           source.ID,
			Target:           target.ID,
			Type:             relationship,
			TimeDeltaSeconds: delta.Seconds(),
			EvidenceCount:    evidence,
			Confidence:       math.Round(confidence*1000) / 1000,
			SourceComponent:  from,
			TargetComponent:  to,
		},
		source: source, target: target, delta: delta, path: path, trace: sharedTrace,
	}, true
}

// isAmplifier reports whether an event makes an existing failure worse rather
// than causing one: a retry storm, a traffic surge, a queue backing up.
func isAmplifier(e model.SignalEvent) bool {
	switch e.Type {
	case model.EventQueueLag, model.EventPoolExhaustion:
		return true
	case model.EventMetricAnomaly:
		return FamilyOf(e.Message) == FamilyTraffic || FamilyOf(e.Detector) == FamilyTraffic
	default:
		return false
	}
}

// isBlocking reports whether an event stops its callers outright.
func isBlocking(e model.SignalEvent) bool {
	return e.Type == model.EventPoolExhaustion || e.Type == model.EventDependencyFailure
}

// sameFamily reports whether two events are about the same kind of signal,
// which is the weakest thing that makes a correlation worth recording at all.
func sameFamily(a, b model.SignalEvent) bool {
	return a.Type == b.Type || FamilyOf(string(a.Type)) == FamilyOf(string(b.Type))
}

func explainEdge(source, target model.SignalEvent, rel model.Relationship, delta time.Duration, path, trace bool) string {
	gap := formatGap(delta)
	switch rel {
	case model.RelCaused:
		return fmt.Sprintf("%s failed %s before %s, %s calls %s, and a failing request touched both",
			source.Component(), gap, target.Component(), target.Component(), source.Component())
	case model.RelPropagatedTo:
		return fmt.Sprintf("%s failed %s before %s, which calls it; no single request was sampled carrying it",
			source.Component(), gap, target.Component())
	case model.RelAmplifiedBy:
		return fmt.Sprintf("%s on %s %s later made the existing failure worse without starting it",
			target.Type, target.Component(), gap)
	case model.RelBlockedBy:
		return fmt.Sprintf("%s on %s blocks its callers outright rather than slowing them",
			source.Type, source.Component())
	case model.RelDependsOn:
		return fmt.Sprintf("%s depends on %s, but the two events are %s apart — too far to be one failure",
			target.Component(), source.Component(), gap)
	case model.RelPreceded:
		if trace {
			return fmt.Sprintf("one request touched %s then %s %s later, with no observed call between them",
				source.Component(), target.Component(), gap)
		}
		return fmt.Sprintf("%s happened %s before %s", source.Subject(), gap, target.Subject())
	default:
		if path {
			return fmt.Sprintf("%s and %s moved together %s apart", source.Component(), target.Component(), gap)
		}
		return fmt.Sprintf("%s and %s moved together %s apart, with no call observed between them",
			source.Component(), target.Component(), gap)
	}
}

func formatGap(d time.Duration) string {
	switch {
	case d < time.Second:
		return fmt.Sprintf("%dms", d.Milliseconds())
	case d < time.Minute:
		return fmt.Sprintf("%.0fs", d.Seconds())
	default:
		return fmt.Sprintf("%.0fm", d.Minutes())
	}
}

// chainOf walks the strongest causal path from the earliest cause to the last
// effect.
//
// It is a greedy walk rather than a search for the best path: an operator
// reads the chain as a story, and the most confident next step at each point
// is the story. The full graph is served beside it for anyone who disagrees.
func chainOf(events []model.SignalEvent, edges []model.CausalEdge) ([]string, []string) {
	if len(events) == 0 {
		return nil, nil
	}

	byID := make(map[string]model.SignalEvent, len(events))
	for _, e := range events {
		byID[e.ID] = e
	}
	outgoing := map[string][]model.CausalEdge{}
	for _, edge := range edges {
		if edge.Type.Causal() {
			outgoing[edge.Source] = append(outgoing[edge.Source], edge)
		}
	}

	start := events[0].ID
	for _, e := range events {
		if e.FirstBad {
			start = e.ID
			break
		}
	}

	chain := []string{start}
	labels := []string{byID[start].Component()}
	visited := map[string]bool{start: true}

	for node := start; ; {
		var best model.CausalEdge
		var found bool
		for _, edge := range outgoing[node] {
			if visited[edge.Target] {
				continue
			}
			// Confidence first, then the shorter gap: two equally supported
			// steps should not swap places between refreshes.
			if !found || edge.Confidence > best.Confidence ||
				(edge.Confidence == best.Confidence && edge.TimeDeltaSeconds < best.TimeDeltaSeconds) {
				best, found = edge, true
			}
		}
		if !found {
			break
		}
		visited[best.Target] = true
		chain = append(chain, best.Target)
		// Consecutive events on one component are one step of the story.
		if label := byID[best.Target].Component(); label != labels[len(labels)-1] {
			labels = append(labels, label)
		}
		node = best.Target
	}

	if len(chain) < 2 {
		return nil, nil
	}
	return chain, labels
}
