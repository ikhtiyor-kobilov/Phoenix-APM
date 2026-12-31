package causal

import (
	"math"
	"slices"
	"sort"
	"time"

	"github.com/phoenix-io/phoenix/internal/model"
)

// Where a request broke.
//
// A request that fails leaves a failed span in every service on its way back
// up, and the parent links say which of them called which. Followed down from
// the top, the failure ends at one place: a service whose own work failed, or
// a dependency that did not answer. That place is read rather than inferred,
// it does not depend on any clock, and a hundred services failing for one
// reason all lead to it.
//
// What no single request can say is settled by looking at the others: whether
// a dependency failed everybody or only this caller, and what happened inside
// a service the trace did not follow the request into.

const (
	// waitShare is how much of the time a caller waited one dependency has to
	// account for before the wait is that dependency's and not the service's.
	waitShare = 0.5
	// stillWorking is how much of the caller's wait the callee has to have
	// been busy for, before "it did not answer in time" is what happened.
	stillWorking = 0.9
	// chance is how unlikely it has to be that the other callers of a
	// dependency saw so few failures by luck, before the dependency is cleared
	// and the one caller it did fail is held responsible.
	chance = 0.01
	// originMinRequests and originMinShare are the least a component has to be
	// behind to be more than one of the stray errors every estate has.
	originMinRequests = 3
	originMinShare    = 0.03
	// slowMinShare, slowRise and slowMinRequests are what it takes for a minute
	// to count as slow: this much of its requests, this many times the usual
	// share, and this many of them in all such minutes together.
	slowMinShare    = 0.05
	slowRise        = 5.0
	slowMinRequests = 5
)

// Break is where one failed request broke.
type Break struct {
	TraceID string
	// Entry is the service whose failure was followed down.
	Entry string
	// Component is what the failure ends at, as the span named it.
	Component string
	// Caller is the service that called it, empty when Component is a service
	// that failed on its own.
	Caller string
	// RefusedBy is who told Component that its request was wrong, as the span
	// named it, when that is what Component failed over.
	RefusedBy string
	// Failed is false when the dependency was slow rather than failing.
	Failed bool
	At     time.Time
	// Services are the ones that failed along the way.
	Services []string
}

// Origin is one component and the failed requests that broke at it.
type Origin struct {
	Component string
	Requests  int
	// Share is of all the failed requests that were followed.
	Share     float64
	FirstSeen time.Time
	// Traces are the requests, earliest first.
	Traces []string
}

// FollowFailures finds where each failed request broke.
func FollowFailures(spans []model.RequestSpan) []Break {
	return follow(spans, (*request).breaks)
}

// FollowWaits finds where each slow request spent its time. The spans are of
// requests that were answered, only later than usual.
func FollowWaits(spans []model.RequestSpan) []Break {
	return follow(spans, (*request).waits)
}

func follow(spans []model.RequestSpan, one func(*request) []Break) []Break {
	var out []Break
	for start := 0; start < len(spans); {
		end := start + 1
		for end < len(spans) && spans[end].TraceID == spans[start].TraceID {
			end++
		}
		out = append(out, one(newRequest(spans[start:end]))...)
		start = end
	}
	return out
}

// ServiceNames is what the services call each other, against what they call
// themselves: a call to `orders.shop.svc.cluster.local` that `orders` answered.
func ServiceNames(spans []model.RequestSpan) map[string]string {
	type id struct{ trace, span string }
	calls := map[id]string{}
	for _, s := range spans {
		if s.Outbound && s.Component != "" {
			calls[id{s.TraceID, s.SpanID}] = s.Component
		}
	}
	names := map[string]string{}
	for _, s := range spans {
		if name := calls[id{s.TraceID, s.ParentSpanID}]; s.Inbound && name != "" && name != s.Service {
			names[name] = s.Service
		}
	}
	return names
}

type request struct {
	spans    []model.RequestSpan
	byID     map[string]int
	children map[string][]int
}

func newRequest(spans []model.RequestSpan) *request {
	r := &request{spans: spans, byID: make(map[string]int, len(spans)), children: map[string][]int{}}
	for i, s := range spans {
		r.byID[s.SpanID] = i
	}
	for i, s := range spans {
		if s.ParentSpanID != "" {
			r.children[s.ParentSpanID] = append(r.children[s.ParentSpanID], i)
		}
	}
	return r
}

// breaks follows every failure nothing above it failed because of: normally
// one, and one more for each part of the request that failed on its own. A
// request that was refused, with no failure behind the refusal, broke nowhere.
func (r *request) breaks() []Break {
	var tops, cutOff []int
	for i, s := range r.spans {
		switch {
		case !s.Failed || !(s.Inbound || s.ParentSpanID == "") || r.explainedAbove(i):
		case r.orphan(i):
			cutOff = append(cutOff, i)
		default:
			tops = append(tops, i)
		}
	}
	// A span whose parent was lost is the middle of the request above it. It
	// stands for the request only when that is all there is.
	if len(tops) == 0 && len(cutOff) > 0 {
		tops = cutOff[:1]
	}

	var out []Break
	for _, i := range tops {
		s := r.spans[i]
		walk := &walk{request: r, seen: map[int]bool{}, services: map[string]bool{}}
		found := Break{TraceID: s.TraceID, Entry: s.Service, At: s.Start.Add(s.Duration)}
		found.Component, found.Caller, found.Failed = walk.resume(i)
		if walk.refused {
			continue
		}
		found.RefusedBy = walk.refusedBy
		found.Services = walk.passed()
		out = append(out, found)
	}
	return out
}

// waits follows the time of a request that did not fail.
func (r *request) waits() []Break {
	for i, s := range r.spans {
		if !s.Inbound || s.ParentSpanID != "" || s.Failed {
			continue
		}
		walk := &walk{request: r, seen: map[int]bool{}, services: map[string]bool{}}
		found := Break{TraceID: s.TraceID, Entry: s.Service, At: s.Start.Add(s.Duration)}
		found.Component, found.Caller, found.Failed = walk.waiting(i, s.Duration)
		found.Services = walk.passed()
		return []Break{found}
	}
	return nil
}

// orphan reports whether a span names a parent that never arrived.
func (r *request) orphan(i int) bool {
	parent := r.spans[i].ParentSpanID
	_, ok := r.byID[parent]
	return parent != "" && !ok
}

// lost finds the failed span that belongs under another one but whose own
// parent never arrived: one that ran while the other did, the outermost first.
func (r *request) lost(under int) (int, bool) {
	from, to := r.spans[under].Start, ended(r.spans[under])
	best := -1
	for i, s := range r.spans {
		if i == under || !s.Failed || !r.orphan(i) || s.Start.Before(from) || ended(s).After(to) {
			continue
		}
		if best < 0 || s.Duration > r.spans[best].Duration {
			best = i
		}
	}
	return best, best >= 0
}

// unreported finds the service one was waiting for through a call nobody
// reported, and for how long: the Java agent sends no span for a call that ran
// into its timeout. The outermost has the longest wait, and the walk goes on
// from there.
func (r *request) unreported(under int, budget time.Duration) (below int, waited time.Duration, ok bool) {
	own := r.spans[under]
	until := own.Start.Add(budget)
	for i, s := range r.spans {
		if !s.Inbound || s.Service == own.Service || !r.orphan(i) || s.Start.Before(own.Start) {
			continue
		}
		wait := min(until.Sub(s.Start), s.Duration)
		if wait > waited && float64(wait) >= waitShare*float64(budget) {
			below, waited, ok = i, wait, true
		}
	}
	return below, waited, ok
}

// explainedAbove reports whether the call this span answers failed too, in
// which case the caller's failure leads here on its own.
func (r *request) explainedAbove(i int) bool {
	parent, ok := r.byID[r.spans[i].ParentSpanID]
	return ok && r.spans[parent].Failed
}

// calls are the outbound calls made while answering a span, through whatever
// internal spans the service has in between.
func (r *request) calls(i int) []int {
	var out []int
	queue, seen := []int{i}, map[int]bool{i: true}
	for len(queue) > 0 {
		at := queue[0]
		queue = queue[1:]
		for _, child := range r.children[r.spans[at].SpanID] {
			switch {
			case seen[child] || r.spans[child].Inbound:
			case r.spans[child].Outbound:
				seen[child] = true
				out = append(out, child)
			default:
				seen[child] = true
				queue = append(queue, child)
			}
		}
	}
	return out
}

// answer is the span of the service that took a call.
func (r *request) answer(call int) (int, bool) {
	for _, child := range r.children[r.spans[call].SpanID] {
		if r.spans[child].Inbound {
			return child, true
		}
	}
	return 0, false
}

type walk struct {
	*request
	seen     map[int]bool
	services map[string]bool
	// refused is set while what the walk ended at is not a failure but an
	// answer: the request was wrong, and the service said so. refusedBy is that
	// service, once the one that asked has failed over it.
	refused   bool
	refusedBy string
}

func (w *walk) passed() []string {
	out := make([]string, 0, len(w.services))
	for name := range w.services {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// resume carries on from a span whose parent was lost.
func (w *walk) resume(i int) (component, caller string, failed bool) {
	if w.spans[i].Outbound {
		return w.call(i)
	}
	return w.service(i)
}

// service follows a service's failure to the call it failed because of, or to
// the service itself when there is none.
func (w *walk) service(i int) (component, caller string, failed bool) {
	own := w.spans[i]
	w.services[own.Service] = true
	if w.seen[i] {
		return own.Service, "", true
	}
	w.seen[i] = true
	calls := w.calls(i)
	last := -1
	for _, c := range calls {
		if !w.spans[c].Failed || w.recovered(own, c, calls) {
			continue
		}
		// The last one: a service gives up at the failure it could not do
		// without, and anything that failed before that did not stop it.
		if last < 0 || ended(w.spans[c]).After(ended(w.spans[last])) {
			last = c
		}
	}
	wrong := own.Inbound && refusedRequest(own.HTTPStatus)
	below, lost := w.lost(i)
	if last >= 0 || (lost && !w.seen[below]) {
		by := ""
		if last >= 0 {
			by = w.spans[last].Component
			component, caller, failed = w.call(last)
		} else {
			component, caller, failed = w.resume(below)
		}
		if !w.refused || wrong {
			return component, caller, failed
		}
		// It sent the request that was refused, and failed over it.
		w.refused, w.refusedBy = false, by
		return own.Service, "", true
	}
	// It has to have been working still: what was answered in time did not
	// stop anybody.
	if below, waited, ok := w.unreported(i, own.Duration); ok && !wrong && ended(w.spans[below]).After(ended(own)) {
		return w.waiting(below, waited)
	}
	w.refused = wrong
	return own.Service, "", true
}

// recovered reports whether a service got over a failed call: the same call
// went through afterwards, or others were still answered after it and what the
// service failed with in the end is an error of its own.
func (w *walk) recovered(own model.RequestSpan, failed int, calls []int) bool {
	bad := w.spans[failed]
	for _, c := range calls {
		later := w.spans[c]
		if later.Failed {
			continue
		}
		if later.Component == bad.Component && !later.Start.Before(ended(bad)) {
			return true
		}
		if own.Exception != "" && own.Exception != bad.Exception &&
			ended(later).After(ended(bad)) && !ended(later).After(ended(own)) {
			return true
		}
	}
	return false
}

// call follows one failed call to whoever took it.
func (w *walk) call(i int) (component, caller string, failed bool) {
	c := w.spans[i]
	w.services[c.Service] = true
	kid, answered := w.answer(i)
	switch {
	case answered && w.spans[kid].Failed && !w.tooLate(kid, c):
		return w.service(kid)
	case refusedRequest(c.HTTPStatus):
		// It was answered, and the answer was that the request was wrong.
		w.refused = true
		return c.Service, "", true
	case answered && float64(w.spans[kid].Duration) >= stillWorking*float64(c.Duration):
		return w.waiting(kid, c.Duration)
	case answered || c.Component == "":
		return c.Service, "", true
	}
	if below, ok := w.lost(i); ok && !w.seen[below] && !w.seen[i] {
		w.seen[i] = true
		return w.resume(below)
	}
	return c.Component, c.Service, true
}

// tooLate reports whether a refusal took longer than the caller waited for it.
// What stopped the caller is then the wait.
func (w *walk) tooLate(kid int, call model.RequestSpan) bool {
	s := w.spans[kid]
	return refusedRequest(s.HTTPStatus) && !refusedRequest(call.HTTPStatus) && s.Duration > call.Duration
}

// waiting follows a caller that gave up into the service it was waiting for:
// to the call that service was itself waiting on, or to the service.
func (w *walk) waiting(i int, budget time.Duration) (component, caller string, failed bool) {
	own := w.spans[i]
	w.services[own.Service] = true
	if w.seen[i] {
		return own.Service, "", true
	}
	w.seen[i] = true

	spent, longest := map[string]time.Duration{}, map[string]int{}
	for _, c := range w.calls(i) {
		s := w.spans[c]
		// Both are on this service's clock, whatever the caller's says.
		took := min(s.Start.Sub(own.Start)+s.Duration, budget) - max(s.Start.Sub(own.Start), 0)
		if took <= 0 {
			continue
		}
		spent[s.Component] += took
		if held, ok := longest[s.Component]; !ok || s.Duration > w.spans[held].Duration {
			longest[s.Component] = c
		}
	}
	most := ""
	for name, took := range spent {
		if took > spent[most] || (took == spent[most] && name < most) {
			most = name
		}
	}
	if float64(spent[most]) < waitShare*float64(budget) {
		if below, waited, ok := w.unreported(i, budget); ok && !w.seen[below] {
			return w.waiting(below, waited)
		}
		return own.Service, "", true
	}
	slow := w.spans[longest[most]]
	if kid, ok := w.answer(longest[most]); ok {
		if w.spans[kid].Failed && !refusedRequest(w.spans[kid].HTTPStatus) {
			return w.service(kid)
		}
		return w.waiting(kid, min(slow.Duration, budget))
	}
	if slow.Component == "" {
		return own.Service, "", true
	}
	return slow.Component, slow.Service, slow.Failed
}

func ended(s model.RequestSpan) time.Time { return s.Start.Add(s.Duration) }

// refusedRequest is a status that says the caller is at fault. Two of the 4xx
// range say the opposite: too slow, and too busy.
func refusedRequest(status uint16) bool {
	return status >= 400 && status < 500 && status != 408 && status != 429
}

// OriginInput is what turns single requests into an answer.
type OriginInput struct {
	Breaks []Break
	// Names maps what a service is called by others to its own name.
	Names map[string]string
	// Outcomes are the calls to the dependencies the breaks end at, everybody's.
	Outcomes []model.CallOutcome
	// Visible is nil, or says which names the reader may be told.
	Visible func(string) bool
	// Window and Start leave out the origins that did not change when the
	// incident started. A zero Start keeps them all.
	Window model.TimeRange
	Start  time.Time
}

// SlowMinutes picks the minutes in which clearly more requests were slow than
// in most: every estate has a few slow requests all day, and those are not a
// problem that started. usual is what was normal before, for a window that is
// slow from end to end.
func SlowMinutes(window, usual []model.MinuteOfRequests) []time.Time {
	normal := medianShare(window)
	if SlowThroughout(window) && len(usual) > 0 {
		normal = medianShare(usual)
	}
	var out []time.Time
	slow := uint64(0)
	for _, m := range window {
		if share := m.Share(); m.Slow > 0 && share >= slowMinShare && share >= slowRise*normal {
			out = append(out, m.Minute)
			slow += m.Slow
		}
	}
	if slow < slowMinRequests {
		return nil
	}
	return out
}

// SlowThroughout reports whether most minutes of a window are slow, so that it
// cannot say itself what is normal.
func SlowThroughout(window []model.MinuteOfRequests) bool {
	return medianShare(window) >= slowMinShare
}

func medianShare(minutes []model.MinuteOfRequests) float64 {
	shares := make([]float64, 0, len(minutes))
	for _, m := range minutes {
		if m.Requests > 0 {
			shares = append(shares, m.Share())
		}
	}
	if len(shares) == 0 {
		return 0
	}
	sort.Float64s(shares)
	return shares[len(shares)/2]
}

// Origins ranks the components that failed requests broke at.
func Origins(in OriginInput) []Origin {
	own := func(name string) string {
		if service, ok := in.Names[name]; ok {
			return service
		}
		return name
	}
	blamed := make([]Break, len(in.Breaks))
	for i, b := range in.Breaks {
		if b.Caller != "" && b.Failed {
			if _, likely := otherCallers(b.Caller, b.Component, in); likely < chance {
				b.Component, b.Caller = b.Caller, ""
			}
		}
		if b.RefusedBy != "" && (in.Visible == nil || in.Visible(own(b.RefusedBy))) {
			// One that refuses everybody has changed what it takes: a route
			// that is gone, a key it no longer knows.
			if errors, likely := otherCallers(b.Component, b.RefusedBy, in); errors >= originMinRequests && likely >= chance {
				b.Component = b.RefusedBy
			}
		}
		b.Component = own(b.Component)
		blamed[i] = b
	}

	// A trace that stops at the door of a service says it failed, not why.
	// That service's own failed requests do.
	inside := map[string]map[string]int{}
	for _, b := range blamed {
		if inside[b.Entry] == nil {
			inside[b.Entry] = map[string]int{}
		}
		inside[b.Entry][b.Component]++
	}
	var behind func(name string, visited []string) string
	behind = func(name string, visited []string) string {
		best, count := name, 0
		for next, n := range inside[name] {
			if n > count || (n == count && next < best) {
				best, count = next, n
			}
		}
		if best == name || count < originMinRequests || slices.Contains(visited, best) {
			return name
		}
		return behind(best, append(visited, name))
	}

	found := map[string]*Origin{}
	for _, b := range blamed {
		name := b.Component
		if b.Caller != "" && len(inside[name]) > 0 {
			name = behind(name, nil)
		}
		if in.Visible != nil && !in.Visible(name) {
			continue
		}
		o := found[name]
		if o == nil {
			o = &Origin{Component: name, FirstSeen: b.At}
			found[name] = o
		}
		o.Requests++
		o.Traces = append(o.Traces, b.TraceID)
		if b.At.Before(o.FirstSeen) {
			o.FirstSeen = b.At
		}
	}
	at := make(map[string]time.Time, len(blamed))
	for _, b := range blamed {
		at[b.TraceID] = b.At
	}
	total := len(blamed)
	for name, o := range found {
		before := 0
		for _, trace := range o.Traces {
			if at[trace].Before(in.Start) {
				before++
			}
		}
		if habitual(before, o.Requests-before, in.Start.Sub(in.Window.From), in.Window.To.Sub(in.Start)) {
			total -= o.Requests
			delete(found, name)
		}
	}
	out := make([]Origin, 0, len(found))
	for _, o := range found {
		o.Share = float64(o.Requests) / float64(total)
		sort.SliceStable(o.Traces, func(i, j int) bool { return at[o.Traces[i]].Before(at[o.Traces[j]]) })
		out = append(out, *o)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Requests != out[j].Requests {
			return out[i].Requests > out[j].Requests
		}
		return out[i].Component < out[j].Component
	})
	return out
}

// Significant are the origins that are more than a stray error.
func Significant(origins []Origin) []Origin {
	var out []Origin
	for _, o := range origins {
		if o.Requests >= originMinRequests && o.Share >= originMinShare {
			out = append(out, o)
		}
	}
	return out
}

// otherCallers is how often a dependency that failed one caller failed the
// others in the same minutes, and how likely it would be to fail them that
// rarely if it treated them alike. Next to impossible means it was serving
// them: an expired password, a wrong address, a network rule. The dependency is
// then not what is broken.
func otherCallers(caller, component string, in OriginInput) (failed, likely float64) {
	// From its first failure to its last, quiet minutes included: only the
	// minutes with a failure in them would make its rate look higher than it is.
	var from, to time.Time
	for _, o := range in.Outcomes {
		if o.Caller != caller || o.Component != component || o.Errors == 0 {
			continue
		}
		if from.IsZero() || o.Minute.Before(from) {
			from = o.Minute
		}
		if o.Minute.After(to) {
			to = o.Minute
		}
	}
	var calls, errors, otherCalls, otherErrors float64
	for _, o := range in.Outcomes {
		if o.Component != component || from.IsZero() || o.Minute.Before(from) || o.Minute.After(to) {
			continue
		}
		if o.Caller == caller {
			calls, errors = calls+float64(o.Calls), errors+float64(o.Errors)
		} else {
			otherCalls, otherErrors = otherCalls+float64(o.Calls), otherErrors+float64(o.Errors)
		}
	}
	if calls == 0 {
		return 0, 1
	}
	return otherErrors, atMost(otherErrors, otherCalls*errors/calls)
}

// atMost is how likely it is to see no more than n failures where this many
// are expected.
func atMost(n, expected float64) float64 {
	term := math.Exp(-expected)
	sum := term
	for i := 1.0; i <= n; i++ {
		term *= expected / i
		sum += term
	}
	return sum
}
