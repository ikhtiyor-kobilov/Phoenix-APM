package investigate

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/phoenix-io/phoenix/internal/causal"
	"github.com/phoenix-io/phoenix/internal/model"
)

// OriginStore reads failed requests whole, so that each can be followed down
// to where it broke. Optional: without it the ranking rests on who failed
// first and who calls whom, as it did before.
type OriginStore interface {
	FailedRequests(ctx context.Context, f model.SignalFilter) ([]model.RequestSpan, error)
	SlowMinutes(ctx context.Context, f model.SignalFilter, baseline model.TimeRange) ([]model.MinuteOfRequests, error)
	SlowRequests(ctx context.Context, f model.SignalFilter, baseline model.TimeRange) ([]model.RequestSpan, error)
	AnsweredBy(ctx context.Context, f model.SignalFilter, names []string) (map[string]string, error)
	CallOutcomes(ctx context.Context, f model.SignalFilter, components []string) ([]model.CallOutcome, error)
}

const (
	// maxQuestioned is how many of the components failures end at are looked
	// into further: whether others could use them, and which service answers
	// to that name. They are the ones most failures end at.
	maxQuestioned = 50
	// originTraces is how many requests of each origin are put on the
	// timeline. One more is added for every service they would leave out.
	originTraces = 25
	// certainRequests and certainShare are the least that has to have broken
	// at a component before it is named without a doubt.
	certainRequests = 5
	certainShare    = 0.4
	// slowCallNS is how long a call inside a slow request has to take to be
	// shown as part of why it was slow. Nothing failed there, so the line for
	// a call slow enough to break its caller would show none of them.
	slowCallNS = 100_000_000
)

// origins is where the window's failed and slow requests broke.
type origins struct {
	// known is false when there was nothing to read them with.
	known bool
	// requests is how many were followed to one of the origins.
	requests int
	ranked   []causal.Origin
	// names maps what a service is called by others to its own name.
	names map[string]string
	// failed and slow are the requests that broke at the origins worth naming.
	failed, slow []string
}

func (e *Engine) followFailures(ctx context.Context, req Request, filter model.SignalFilter, visible func(string) bool, result *Investigation) origins {
	if e.origins == nil {
		return origins{}
	}
	spans, err := e.origins.FailedRequests(ctx, filter)
	if err != nil {
		e.logger.Warn("investigate: failed requests unavailable", "error", err)
		result.note("the failed requests could not be read whole, so where each of them broke counted for nothing in the ranking", model.Say("say.note.noOrigins"))
		return origins{}
	}
	breaks := causal.FollowFailures(spans)
	names := causal.ServiceNames(spans)
	late := e.slowRequests(ctx, req, filter)
	waits := causal.FollowWaits(late)
	for name, service := range causal.ServiceNames(late) {
		names[name] = service
	}
	breaks = append(breaks, waits...)

	// The calls these requests were stopped by, commonest first.
	counts := map[string]int{}
	for _, b := range breaks {
		switch {
		case b.Caller != "":
			counts[b.Component]++
		case b.RefusedBy != "":
			counts[b.RefusedBy]++
		}
	}
	questioned := make([]string, 0, len(counts))
	for name := range counts {
		questioned = append(questioned, name)
	}
	slices.SortFunc(questioned, func(a, b string) int {
		if counts[a] != counts[b] {
			return counts[b] - counts[a]
		}
		if a < b {
			return -1
		}
		return 1
	})
	questioned = questioned[:min(len(questioned), maxQuestioned)]

	// Neither answer is needed to have one: without them a dependency keeps
	// the name it was called by, and the blame.
	everybody := filter
	everybody.Service, everybody.Services = "", nil
	outcomes, err := e.origins.CallOutcomes(ctx, everybody, questioned)
	if err != nil {
		e.logger.Warn("investigate: call outcomes unavailable", "error", err)
	}
	unknown := slices.DeleteFunc(slices.Clone(questioned), func(name string) bool { return names[name] != "" })
	answered, err := e.origins.AnsweredBy(ctx, everybody, unknown)
	if err != nil {
		e.logger.Warn("investigate: service names unavailable", "error", err)
	}
	for name, service := range answered {
		if name != service {
			names[name] = service
		}
	}

	found := origins{known: true, names: names}
	found.ranked = causal.Origins(causal.OriginInput{
		Breaks: breaks, Names: names, Outcomes: outcomes, Visible: visible, Window: req.Range, Start: req.StartedAt,
	})
	for _, origin := range found.ranked {
		found.requests += origin.Requests
	}
	wasSlow := make(map[string]bool, len(waits))
	for _, b := range waits {
		wasSlow[b.TraceID] = true
	}
	for _, trace := range tracesOf(causal.Significant(found.ranked), breaks) {
		if wasSlow[trace] {
			found.slow = append(found.slow, trace)
		} else {
			found.failed = append(found.failed, trace)
		}
	}
	return found
}

// slowRequests reads the requests of the minutes in which more were slow than
// usual. None is the common answer, and also the answer when it cannot tell.
func (e *Engine) slowRequests(ctx context.Context, req Request, filter model.SignalFilter) []model.RequestSpan {
	baseline := baselineWindow(req.Range)
	minutes, err := e.origins.SlowMinutes(ctx, filter, baseline)
	if err != nil {
		e.logger.Warn("investigate: slow requests unavailable", "error", err)
		return nil
	}
	var usual []model.MinuteOfRequests
	if causal.SlowThroughout(minutes) {
		before := filter
		before.Range = model.TimeRange{From: req.Range.From.Add(-req.Range.Duration()), To: req.Range.From}
		if usual, err = e.origins.SlowMinutes(ctx, before, baseline); err != nil {
			e.logger.Warn("investigate: the hour before is unavailable", "error", err)
		}
	}
	slow := causal.SlowMinutes(minutes, usual)
	if len(slow) == 0 {
		return nil
	}
	during := filter
	if from := slow[0]; from.After(during.Range.From) {
		during.Range.From = from
	}
	if to := slow[len(slow)-1].Add(time.Minute); to.Before(during.Range.To) {
		during.Range.To = to
	}
	spans, err := e.origins.SlowRequests(ctx, during, baseline)
	if err != nil {
		e.logger.Warn("investigate: slow requests unavailable", "error", err)
		return nil
	}
	return spans
}

// tracesOf picks the requests to look at closely: the first of each origin,
// and one for every service that only failed in later ones.
func tracesOf(ranked []causal.Origin, breaks []causal.Break) []string {
	failed := make(map[string][]string, len(breaks))
	for _, b := range breaks {
		failed[b.TraceID] = append(failed[b.TraceID], b.Services...)
	}
	var out []string
	seen := map[string]bool{}
	for _, o := range ranked {
		for i, trace := range o.Traces {
			fresh := slices.ContainsFunc(failed[trace], func(s string) bool { return !seen[s] })
			if i >= originTraces && !fresh {
				continue
			}
			for _, service := range failed[trace] {
				seen[service] = true
			}
			out = append(out, trace)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// renamed gives every event the name the map uses for what was called: the
// service's own, not the address a caller reached it at.
func (o origins) renamed(events []model.SignalEvent) []model.SignalEvent {
	if len(o.names) == 0 {
		return events
	}
	out := slices.Clone(events)
	for i := range out {
		if service := o.names[out[i].Dependency]; service != "" {
			out[i].Dependency = service
		}
	}
	return out
}

// renamedShares is the same for shares counted by name.
func (o origins) renamedShares(shares map[string]float64) map[string]float64 {
	if len(o.names) == 0 || shares == nil {
		return shares
	}
	out := make(map[string]float64, len(shares))
	for name, share := range shares {
		if service := o.names[name]; service != "" {
			name = service
		}
		out[name] = max(out[name], share)
	}
	return out
}

// ofTheIncident replaces the sample of failures with the failures of the
// requests that broke where most did. Every estate has a request that failed
// an hour ago for a reason of its own; it is the first failure of its service,
// and reasoning about what came first would start from it. Those stay on the
// timeline: they are what beside returns.
func (e *Engine) ofTheIncident(ctx context.Context, filter model.SignalFilter, topology model.Topology, o origins,
	events, chronic []model.SignalEvent) (kept, beside []model.SignalEvent) {
	if len(o.failed)+len(o.slow) == 0 {
		return events, nil
	}
	var focused []model.SignalEvent
	var err error
	filter.Limit = spreadEventLimit
	if len(o.failed) > 0 {
		filter.TraceIDs = o.failed
		focused, err = e.signals.FailureEvents(ctx, filter)
	}
	if len(o.slow) > 0 && err == nil {
		var late []model.SignalEvent
		filter.TraceIDs, filter.SlowThresholdNS = o.slow, slowCallNS
		late, err = e.signals.FailureEvents(ctx, filter)
		focused = append(focused, late...)
	}
	if err != nil || len(focused) == 0 {
		e.logger.Warn("investigate: the failures of the followed requests are unavailable", "error", err)
		return events, nil
	}
	old := make(map[string]bool, len(chronic))
	for _, event := range chronic {
		old[event.Fingerprint] = true
	}
	taken := make(map[string]bool, len(focused))
	for _, event := range withoutHidden(o.renamed(focused), topology, filter.AllowedServices) {
		if !old[event.Fingerprint] {
			kept, taken[event.ID] = append(kept, event), true
		}
	}
	for _, event := range events {
		if !taken[event.ID] {
			beside = append(beside, event)
		}
	}
	return kept, beside
}

// unseen is an event for each place requests broke at that no failure is
// recorded on. A service that was only slow has none of its own, and a caller
// that ran into its timeout may have sent no span for the call: without one the
// component most of them lead to would not even be a candidate.
func (o origins) unseen(events []model.SignalEvent, environment string) []model.SignalEvent {
	named := make(map[string]bool, len(events))
	for i := range events {
		named[events[i].Component()] = true
	}
	var out []model.SignalEvent
	for _, origin := range causal.Significant(o.ranked) {
		if named[origin.Component] {
			continue
		}
		out = append(out, model.SignalEvent{
			Timestamp: origin.FirstSeen.UTC(), Type: model.EventTimeout, Severity: model.SeverityHigh,
			TraceID: origin.Traces[0], Service: origin.Component, Environment: environment,
			Message:       fmt.Sprintf("%d requests failed or came late waiting for %s", origin.Requests, origin.Component),
			MessagePhrase: model.Say("say.event.waited", "count", origin.Requests, "component", origin.Component),
		}.DeriveID())
	}
	return out
}

// temper keeps a high score from passing for a certain answer when next to no
// request broke at the component it belongs to. Something always scores best,
// also in an hour in which nothing is wrong.
func (o origins) temper(c Certainty, candidates []model.RootCauseCandidate) Certainty {
	if !o.known || c.Level != CertaintyConclusive {
		return c
	}
	top := candidates[0].Component
	if o.requests == 0 {
		return Certainty{CertaintyAmbiguous, fmt.Sprintf("%s leads, but no request broke or was slow, so nothing shows that a problem started there", top),
			model.Say("say.certainty.noRequests", "component", top)}
	}
	if n := o.startedAt(top); n < certainRequests || float64(n) < certainShare*float64(o.requests) {
		return Certainty{CertaintyAmbiguous, fmt.Sprintf("%s leads, but only %d of the %d failed or slow requests broke there", top, n, o.requests),
			model.Say("say.certainty.fewRequests", "component", top, "count", n, "total", o.requests)}
	}
	return c
}

func (o origins) shares() map[string]float64 {
	if len(causal.Significant(o.ranked)) == 0 {
		return nil
	}
	out := make(map[string]float64, len(o.ranked))
	for _, origin := range o.ranked {
		out[origin.Component] = origin.Share
	}
	return out
}

// first puts the origins at the head of a list of services that will be cut
// short: they are the ones worth a closer look.
func (o origins) first(services []string) []string {
	out := make([]string, 0, len(services))
	for _, origin := range causal.Significant(o.ranked) {
		if slices.Contains(services, origin.Component) {
			out = append(out, origin.Component)
		}
	}
	for _, name := range services {
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// startedAt is how many of the failed requests broke at a component.
func (o origins) startedAt(component string) int {
	for _, origin := range o.ranked {
		if origin.Component == component {
			return origin.Requests
		}
	}
	return 0
}
