//go:build integration

package investigate_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"sort"
	"time"

	"github.com/phoenix-io/phoenix/internal/model"
)

// A company to break. The estate is drawn from a seed, so two seeds are two
// companies: a gateway, a few edge services, many product services, fewer
// domain services under them and a handful of core ones everybody ends up at,
// with the databases, caches, broker and third parties they call.
//
// Requests are played through it call by call. A failure is only ever injected
// where the outage is; everything above it fails because a call it made failed
// or took longer than it was willing to wait, which is how the errors of a real
// outage come about, and in the order they come about.

type depKind int

const (
	depService depKind = iota
	depDB
	depCache
	depBroker
	depExternal
)

type dep struct {
	name string
	kind depKind
	// soft is a call the service can do without: it logs the failure on the
	// client span and answers anyway.
	soft bool
}

type estate struct {
	services  []string
	deps      map[string][]dep
	entries   [][2]string // edge service and product service of each endpoint
	databases []string
	external  []string
	// serves is every component each endpoint's request touches.
	serves []map[string]bool
}

const (
	gateway     = "gateway"
	brokerName  = "kafka-main"
	callTimeout = 2 * time.Second
)

func newEstate(seed uint64, size int) *estate {
	rng := rand.New(rand.NewPCG(seed, uint64(size)))
	e := &estate{deps: map[string][]dep{}}
	named := func(prefix string, n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("%s-%03d", prefix, i)
		}
		return out
	}
	edges := named("edge", max(3, size/20))
	core := named("core", max(4, size/12))
	domain := named("domain", size*3/10)
	product := named("product", size-1-len(edges)-len(core)-len(domain))
	e.services = slices.Concat([]string{gateway}, edges, product, domain, core)
	e.external = []string{"api.cardpay.example", "maps.geo.example", "sms.notify.example"}
	caches := named("redis", max(2, size/60))

	database := func() dep {
		// One in four shares somebody else's database.
		if len(e.databases) > 2 && rng.IntN(4) == 0 {
			return dep{name: e.databases[rng.IntN(len(e.databases))], kind: depDB}
		}
		name := fmt.Sprintf("db-%03d", len(e.databases))
		e.databases = append(e.databases, name)
		return dep{name: name, kind: depDB}
	}
	pick := func(from []string, n int) []dep {
		var out []dep
		for _, i := range rng.Perm(len(from))[:n] {
			out = append(out, dep{name: from[i]})
		}
		return out
	}
	for _, s := range core {
		e.deps[s] = []dep{database()}
		if rng.IntN(2) == 0 {
			e.deps[s] = append([]dep{{name: caches[rng.IntN(len(caches))], kind: depCache, soft: rng.IntN(3) == 0}}, e.deps[s]...)
		}
	}
	for _, s := range domain {
		e.deps[s] = pick(core, 1+rng.IntN(2))
		if rng.IntN(10) < 7 {
			e.deps[s] = append(e.deps[s], database())
		}
		if rng.IntN(8) == 0 {
			e.deps[s] = append(e.deps[s], dep{name: e.external[rng.IntN(len(e.external))], kind: depExternal})
		}
		if rng.IntN(6) == 0 {
			e.deps[s] = append(e.deps[s], dep{name: brokerName, kind: depBroker})
		}
	}
	// Everything there is an outage for has somebody who cannot do without it.
	needed := func(layer []string, d dep) {
		for _, s := range layer {
			if slices.ContainsFunc(e.deps[s], func(o dep) bool { return o.kind == d.kind && !o.soft }) {
				return
			}
		}
		e.deps[layer[0]] = append(e.deps[layer[0]], d)
	}
	needed(domain, dep{name: e.external[0], kind: depExternal})
	needed(domain, dep{name: brokerName, kind: depBroker})
	needed(core, dep{name: caches[0], kind: depCache})
	for i, s := range product {
		e.deps[s] = pick(domain, 1+rng.IntN(2))
		if rng.IntN(3) == 0 {
			e.deps[s] = append(e.deps[s], database())
		}
		e.entries = append(e.entries, [2]string{edges[i%len(edges)], s})
	}
	for _, entry := range e.entries {
		touched := map[string]bool{gateway: true, entry[0]: true}
		var walk func(string)
		walk = func(s string) {
			touched[s] = true
			for _, d := range e.deps[s] {
				if touched[d.name] = true; d.kind == depService {
					walk(d.name)
				}
			}
		}
		walk(entry[1])
		e.serves = append(e.serves, touched)
	}
	return e
}

// share is how much of the traffic touches a component.
func (e *estate) share(name string) float64 {
	n := 0
	for _, touched := range e.serves {
		if touched[name] {
			n++
		}
	}
	return float64(n) / float64(len(e.serves))
}

// callersOf is every service that calls a component itself, and cannot do
// without it.
func (e *estate) callersOf(name string) []string {
	var out []string
	for _, s := range e.services {
		if slices.ContainsFunc(e.deps[s], func(d dep) bool { return d.name == name && !d.soft }) {
			out = append(out, s)
		}
	}
	return out
}

// one draws a component whose failure reaches between from and to of the
// traffic; the nearest to that range when the estate has none in it.
func (e *estate) one(rng *rand.Rand, names []string, from, to float64) string {
	names = slices.DeleteFunc(slices.Clone(names), func(n string) bool { return n != gateway && e.share(n) == 0 })
	inside := slices.DeleteFunc(slices.Clone(names), func(n string) bool { return e.share(n) < from || e.share(n) > to })
	if len(inside) > 0 {
		return inside[rng.IntN(len(inside))]
	}
	sort.SliceStable(names, func(i, j int) bool {
		off := func(n string) float64 { return max(from-e.share(n), e.share(n)-to) }
		return off(names[i]) < off(names[j])
	})
	return names[0]
}

func (e *estate) layer(prefix string) []string {
	return slices.DeleteFunc(slices.Clone(e.services), func(s string) bool { return len(s) < len(prefix) || s[:len(prefix)] != prefix })
}

// failure is what a span says when it fails.
type failure struct {
	kind, message, frame string
	status               uint16
	// unforeseen is a refusal the caller has no answer for, and fails over.
	unforeseen bool
}

// world is what is wrong, and where. Every hook answers for one call at one
// moment and says nothing (ok false, nil) when that call is not affected.
type world struct {
	// backend overrides a call to a database, cache, broker or third party.
	backend func(caller string, d dep, at time.Time, rng *rand.Rand) (took time.Duration, failed *failure, ok bool)
	// service overrides a service's own work: extra time spent in it, and its
	// own failure, before it has called anybody.
	service func(name string, at time.Time, rng *rand.Rand) (extra time.Duration, failed *failure)
	// after is a service failing on its own once its calls are done.
	after func(name string, at time.Time) *failure
	// down is a service that is not there: nobody answers and it sends nothing.
	down func(name string, at time.Time) bool
	// retries is how many more times a failed call to a component is made.
	retries map[string]int
	// skew is how far a service's clock is off.
	skew map[string]time.Duration
	// refuses is one service telling another that its request was wrong.
	refuses func(caller, callee string, at time.Time) *failure
	// noContext are services that do not pass their trace on.
	noContext map[string]bool
	// mute is an SDK that sends no span for a call that timed out.
	mute bool
}

type simulation struct {
	estate *estate
	world  world
	rng    *rand.Rand
	env    string
	// bare sends what an SDK records by default: no peer.service anywhere, a
	// service called by its cluster address.
	bare bool
	// lossy is a collector that drops one span in twenty, and services that
	// make their calls side by side rather than one after the other.
	lossy bool
	spans []model.Span
	ids   *rand.Rand
}

// Ids are the one thing a seed must not repeat: the store drops a batch it has
// already been sent, and takes a second run of the same company for one.
func (s *simulation) trace() (id model.TraceID) {
	for i := range id {
		id[i] = byte(s.ids.UintN(256))
	}
	return id
}

func (s *simulation) spanID() (id model.SpanID) {
	for i := range id {
		id[i] = byte(s.ids.UintN(256))
	}
	id[0] |= 1
	return id
}

// about is a duration that varies the way latencies do: never less than half,
// now and then several times as long.
func (s *simulation) about(d time.Duration) time.Duration {
	x := 0.6 + 0.4*s.rng.ExpFloat64()
	return time.Duration(float64(d) * min(x, 6))
}

func (s *simulation) emit(span model.Span, failed *failure) {
	if s.lossy && s.ids.IntN(20) == 0 {
		return
	}
	span.DeploymentEnv = s.env
	span.Timestamp = span.Timestamp.Add(s.world.skew[span.ServiceName])
	if failed != nil {
		span.StatusCode = model.StatusError
		span.StatusMessage = failed.message
		if failed.kind != "" {
			attrs := map[string]string{"exception.type": failed.kind, "exception.message": failed.message}
			if failed.frame != "" {
				attrs["exception.stacktrace"] = "Traceback (most recent call last):\n  " + failed.frame + "\n" + failed.kind + ": " + failed.message
			}
			span.Events = []model.Event{{Timestamp: span.Timestamp.Add(time.Duration(span.DurationNS)), Name: "exception", Attributes: attrs}}
		}
	}
	s.spans = append(s.spans, span)
}

// request plays one request to an endpoint.
func (s *simulation) request(endpoint int, at time.Time) {
	entry := s.estate.entries[endpoint]
	s.serve(gateway, []dep{{name: entry[0]}}, []dep{{name: entry[1]}}, s.trace(), model.SpanID{}, at)
}

// serve is one service answering one request. calls is what it calls, and
// below what the first of those calls in turn, for the two layers whose calls
// depend on the endpoint rather than on the service.
func (s *simulation) serve(name string, calls, below []dep, trace model.TraceID, parent model.SpanID, at time.Time) (time.Duration, *failure) {
	id := s.spanID()
	cursor := at.Add(s.about(2 * time.Millisecond))
	var failed *failure
	if s.world.service != nil {
		var extra time.Duration
		extra, failed = s.world.service(name, at, s.rng)
		cursor = cursor.Add(extra)
	}
	together := s.lossy && len(calls) > 1
	latest := cursor
	if failed == nil {
		for _, d := range calls {
			took, bad := s.call(name, d, below, trace, id, cursor)
			for try := s.world.retries[d.name]; bad != nil && try > 0; try-- {
				cursor = cursor.Add(took + 50*time.Millisecond)
				took, bad = s.call(name, d, below, trace, id, cursor)
			}
			if together {
				if end := cursor.Add(took); end.After(latest) {
					latest = end
				}
			} else {
				cursor = cursor.Add(took)
			}
			if bad != nil && !d.soft && failed == nil {
				// It answers for the call that failed, in its own words.
				failed = &failure{status: 500, message: "request failed"}
				if bad.status == 504 {
					failed.status = 504
				}
				if bad.status >= 400 && bad.status < 500 && !bad.unforeseen {
					failed.status = bad.status
				}
				if !together {
					break
				}
			}
			below = nil
		}
	}
	if together && latest.After(cursor) {
		cursor = latest
	}
	if s.world.after != nil && failed == nil {
		failed = s.world.after(name, at)
	}
	cursor = cursor.Add(s.about(time.Millisecond))
	span := model.Span{
		Timestamp: at, TraceID: trace, SpanID: id, ParentSpanID: parent, ServiceName: name,
		Name: "GET /" + name, Kind: model.KindServer, HTTPMethod: "GET", HTTPRoute: "/" + name + "/{id}",
		HTTPStatusCode: 200, DurationNS: uint64(cursor.Sub(at)),
	}
	shown := failed
	if failed != nil {
		span.HTTPStatusCode = failed.status
		if failed.status < 500 {
			shown = nil // a server does not count the caller's mistake as its error
		}
	}
	s.emit(span, shown)
	return cursor.Sub(at), failed
}

// call is one outbound call, seen by the caller.
func (s *simulation) call(from string, d dep, below []dep, trace model.TraceID, parent model.SpanID, at time.Time) (time.Duration, *failure) {
	span := model.Span{Timestamp: at, TraceID: trace, SpanID: s.spanID(), ParentSpanID: parent, ServiceName: from, Kind: model.KindClient}
	var took time.Duration
	var failed *failure
	if d.kind == depService {
		span.Name, span.HTTPMethod, span.HTTPRoute = "GET", "GET", ""
		span.NetPeerName = d.name
		if s.bare {
			span.NetPeerName = d.name + ".shop.svc.cluster.local"
		} else {
			span.PeerService = d.name
		}
		if s.world.down != nil && s.world.down(d.name, at) {
			took = s.about(time.Millisecond)
			failed = &failure{kind: "ConnectionRefusedError", message: "connect ECONNREFUSED 10.2.0.17:8080"}
		} else {
			innerTrace, innerParent := trace, span.SpanID
			if s.world.noContext[from] {
				innerTrace, innerParent = s.trace(), model.SpanID{}
			}
			calls := s.estate.deps[d.name]
			if below != nil {
				calls = below
			}
			var bad *failure
			if s.world.refuses != nil {
				bad = s.world.refuses(from, d.name, at)
			}
			if bad != nil {
				took = s.about(time.Millisecond)
				s.emit(model.Span{Timestamp: at.Add(500 * time.Microsecond), TraceID: innerTrace, SpanID: s.spanID(), ParentSpanID: innerParent,
					ServiceName: d.name, Name: "POST", Kind: model.KindServer, HTTPMethod: "POST", HTTPStatusCode: bad.status, DurationNS: uint64(took)}, nil)
			} else {
				took, bad = s.serve(d.name, calls, nil, innerTrace, innerParent, at.Add(500*time.Microsecond))
			}
			took += time.Millisecond
			switch {
			case took > callTimeout:
				if s.world.mute {
					return callTimeout, &failure{status: 504}
				}
				took = callTimeout
				failed = &failure{kind: "TimeoutError", message: "timeout of 2000ms exceeded", status: 504}
			case bad != nil:
				span.HTTPStatusCode = bad.status
				failed = &failure{message: fmt.Sprintf("Request failed with status code %d", bad.status), status: bad.status, unforeseen: bad.unforeseen}
			default:
				span.HTTPStatusCode = 200
			}
		}
	} else {
		took = s.about(4 * time.Millisecond)
		if s.world.backend != nil {
			if t, bad, ok := s.world.backend(from, d, at, s.rng); ok {
				took, failed = t, bad
			}
		}
		span.NetPeerName = d.name
		if !s.bare && d.kind != depExternal {
			span.PeerService = d.name
		}
		switch d.kind {
		case depDB:
			span.Name, span.DBSystem, span.DBName = "SELECT items", "postgresql", "app"
			span.DBStatement = "SELECT * FROM items WHERE id = 7"
		case depCache:
			span.Name, span.DBSystem, span.DBStatement = "GET", "redis", "GET item:7"
		case depBroker:
			span.Name, span.Kind, span.MessagingSystem, span.MessagingOperation = "events publish", model.KindProducer, "kafka", "publish"
		case depExternal:
			span.Name, span.HTTPMethod = "POST", "POST"
			span.HTTPStatusCode = 200
			if failed != nil {
				span.HTTPStatusCode = failed.status
			}
			if took > callTimeout {
				took, span.HTTPStatusCode = callTimeout, 0
				failed = &failure{kind: "TimeoutError", message: "timeout of 2000ms exceeded", status: 504}
			}
		}
	}
	span.DurationNS = uint64(took)
	s.emit(span, failed)
	return took, failed
}
