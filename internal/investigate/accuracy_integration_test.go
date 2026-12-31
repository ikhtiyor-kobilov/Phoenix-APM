//go:build integration

package investigate_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/phoenix-io/phoenix/internal/config"
	"github.com/phoenix-io/phoenix/internal/investigate"
	"github.com/phoenix-io/phoenix/internal/model"
	"github.com/phoenix-io/phoenix/internal/servicegraph"
	chstore "github.com/phoenix-io/phoenix/internal/storage/clickhouse"
)

// How often is the main problem the right one?
//
// Every outage below is played through a simulated company, its spans go
// through the collector's own graph matcher into a real ClickHouse, and the
// engine is asked what the map's deep inspection asks: the last hour, no
// incident, no hint. What broke is known because this file broke it.
//
// The answers were written before the first run. When a number here is poor,
// the engine is what changes, not the outage: weakening a scenario until it
// passes measures nothing.
//
// Left alone it plays each outage once, in a small company with the least
// helpful telemetry, and fails when the answers get worse. The full measurement
// takes minutes and is asked for:
//
//	PHOENIX_ACCURACY_SIZES=120,250,500  how many services
//	PHOENIX_ACCURACY_SEEDS=1,2,3        which companies
//	PHOENIX_ACCURACY_ONLY=slow|down     only the outages named like this
//	PHOENIX_ACCURACY_REPORT=out.md      where to write the table

const (
	calmFor   = 20 * time.Minute
	brokenFor = 6 * time.Minute

	// The least the engine may do before this fails. Below what it does: the
	// companies are drawn once, but the clock they run on is today's.
	leastRight = 0.9
)

// outage is one way to break an estate. It returns what is wrong and every
// component that is a right answer to "where do I start".
type outage struct {
	name string
	// quiet has no main problem. The right answer is not to name one.
	quiet bool
	setup func(e *estate, rng *rand.Rand, start time.Time) (world, []string)
	// and is a second thing that broke, on its own: it must be among the first
	// three candidates too.
	both bool
}

func refused(port string) *failure {
	return &failure{kind: "OperationalError", message: "connection to server at \"10.2.0.9\", port " + port + " failed: Connection refused"}
}

// breaking is a backend that fails every call from start on.
func breaking(name string, start time.Time, took time.Duration, failed *failure) world {
	return world{backend: func(_ string, d dep, at time.Time, _ *rand.Rand) (time.Duration, *failure, bool) {
		return took, failed, d.name == name && !at.Before(start)
	}}
}

// throwing is a service whose own code fails a share of its requests.
func throwing(name string, start time.Time, share float64, failed *failure) world {
	return world{service: func(s string, at time.Time, rng *rand.Rand) (time.Duration, *failure) {
		if s == name && !at.Before(start) && rng.Float64() < share {
			return 0, failed
		}
		return 0, nil
	}}
}

func bug(status uint16) *failure {
	return &failure{kind: "KeyError", message: "'currency'", frame: `File "/app/service/handlers.py", line 88, in load`, status: status}
}

var outages = []outage{
	{name: "database down", setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		db := e.one(rng, e.databases, 0.15, 0.6)
		return breaking(db, start, time.Millisecond, refused("5432")), []string{db}
	}},
	{name: "database out of connections", setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		db := e.one(rng, e.databases, 0.15, 0.6)
		return breaking(db, start, 3*time.Millisecond, &failure{kind: "OperationalError", message: "FATAL: sorry, too many clients already"}), []string{db}
	}},
	{name: "database slow, callers time out", setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		db := e.one(rng, e.databases, 0.15, 0.6)
		return world{backend: func(_ string, d dep, at time.Time, rng *rand.Rand) (time.Duration, *failure, bool) {
			return 2500*time.Millisecond + time.Duration(rng.IntN(1500))*time.Millisecond, nil, d.name == db && !at.Before(start)
		}}, []string{db}
	}},
	{name: "database fails one query in ten", setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		db := e.one(rng, e.databases, 0.2, 0.7)
		return world{backend: func(_ string, d dep, at time.Time, rng *rand.Rand) (time.Duration, *failure, bool) {
			return 20 * time.Millisecond, &failure{kind: "DeadlockDetected", message: "deadlock detected"},
				d.name == db && !at.Before(start) && rng.IntN(10) == 0
		}}, []string{db}
	}},
	{name: "bug in a core service", setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		s := e.one(rng, e.layer("core"), 0.15, 0.6)
		return throwing(s, start, 1, bug(500)), []string{s}
	}},
	{name: "bug in a service few use", setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		s := e.one(rng, e.layer("domain"), 0.04, 0.12)
		return throwing(s, start, 1, bug(500)), []string{s}
	}},
	{name: "service down", setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		s := e.one(rng, e.layer("core"), 0.15, 0.6)
		return world{down: func(name string, at time.Time) bool { return name == s && !at.Before(start) }}, []string{s}
	}},
	{name: "service hangs", setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		s := e.one(rng, e.layer("core"), 0.15, 0.6)
		return world{service: func(name string, at time.Time, _ *rand.Rand) (time.Duration, *failure) {
			if name == s && !at.Before(start) {
				return 5 * time.Second, nil
			}
			return 0, nil
		}}, []string{s}
	}},
	{name: "cache down", setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		var caches []string
		for _, s := range e.layer("core") {
			for _, d := range e.deps[s] {
				if d.kind == depCache && !d.soft {
					caches = append(caches, d.name)
				}
			}
		}
		c := e.one(rng, caches, 0.1, 0.9)
		return breaking(c, start, time.Millisecond, &failure{kind: "ConnectionError", message: "Error 111 connecting to 10.2.0.8:6379. Connection refused."}), []string{c}
	}},
	{name: "broker down", setup: func(_ *estate, _ *rand.Rand, start time.Time) (world, []string) {
		return breaking(brokerName, start, 30*time.Millisecond, &failure{kind: "KafkaConnectionError", message: "NoBrokersAvailable"}), []string{brokerName}
	}},
	{name: "third party answers 500", setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		x := e.one(rng, e.external, 0.05, 0.6)
		return breaking(x, start, 80*time.Millisecond, &failure{message: "Request failed with status code 500", status: 500}), []string{x}
	}},
	{name: "third party hangs", setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		x := e.one(rng, e.external, 0.05, 0.6)
		return breaking(x, start, 30*time.Second, nil), []string{x}
	}},
	{name: "bad deploy", setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		s := e.one(rng, e.layer("domain"), 0.05, 0.3)
		return throwing(s, start, 0.5, bug(500)), []string{s}
	}},
	{name: "service that fails and recovers in turns", setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		s := e.one(rng, e.layer("core"), 0.15, 0.6)
		return world{service: func(name string, at time.Time, _ *rand.Rand) (time.Duration, *failure) {
			if name == s && !at.Before(start) && int(at.Sub(start).Seconds())%60 < 20 {
				return 0, bug(500)
			}
			return 0, nil
		}}, []string{s}
	}},
	{name: "bug in the gateway itself", setup: func(_ *estate, _ *rand.Rand, start time.Time) (world, []string) {
		return throwing(gateway, start, 0.5, bug(500)), []string{gateway}
	}},
	{name: "database down beside an old failure", setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		db := e.one(rng, e.databases, 0.15, 0.6)
		old := e.one(rng, e.layer("product"), 0, 0.02)
		return world{
			backend: breaking(db, start, time.Millisecond, refused("5432")).backend,
			// Failing since long before, all the time, and nobody depends on it.
			service: throwing(old, time.Time{}, 1, &failure{kind: "TemplateError", message: "missing footer", status: 500}).service,
		}, []string{db}
	}},
	{name: "clocks that disagree", setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		db := e.one(rng, e.databases, 0.15, 0.6)
		w := breaking(db, start, time.Millisecond, refused("5432"))
		w.skew = map[string]time.Duration{}
		for _, s := range e.services {
			w.skew[s] = time.Duration(rng.IntN(400)-200) * time.Millisecond
		}
		// The one that sees it first says it saw it last.
		for _, s := range e.callersOf(db) {
			w.skew[s] = 3 * time.Second
		}
		return w, []string{db}
	}},
	{name: "a service that drops the trace", setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		db := e.one(rng, e.databases, 0.15, 0.6)
		w := breaking(db, start, time.Millisecond, refused("5432"))
		w.noContext = map[string]bool{}
		for i, s := range e.layer("domain") {
			w.noContext[s] = i%3 == 0
		}
		return w, []string{db}
	}},
	{name: "one service's password expired", setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		// The database is fine: everybody else who uses it says so.
		shared := slices.DeleteFunc(slices.Clone(e.databases), func(db string) bool { return len(e.callersOf(db)) < 3 })
		if len(shared) == 0 {
			// A small company may have none, and then the others are given one.
			shared = e.databases[:1]
			for _, s := range e.layer("domain")[:3] {
				if !slices.Contains(e.callersOf(shared[0]), s) {
					e.deps[s] = append(e.deps[s], dep{name: shared[0], kind: depDB})
				}
			}
		}
		db := e.one(rng, shared, 0.1, 0.9)
		s := e.one(rng, e.callersOf(db), 0.03, 0.4)
		return world{backend: func(caller string, d dep, at time.Time, _ *rand.Rand) (time.Duration, *failure, bool) {
			return 3 * time.Millisecond, &failure{kind: "OperationalError", message: "FATAL: password authentication failed for user \"app\""},
				d.name == db && caller == s && !at.Before(start)
		}}, []string{s}
	}},
	{name: "overload made worse by retries", setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		s := e.one(rng, e.layer("core"), 0.15, 0.6)
		w := throwing(s, start, 0.8, &failure{kind: "RejectedExecutionError", message: "queue is full", status: 503})
		w.retries = map[string]int{s: 3}
		return w, []string{s}
	}},
	{name: "two unrelated outages at once", both: true, setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		db := e.one(rng, e.databases, 0.15, 0.4)
		apart := slices.DeleteFunc(e.layer("domain"), func(s string) bool {
			return e.share(s) == 0 || slices.ContainsFunc(e.serves, func(touched map[string]bool) bool { return touched[s] && touched[db] })
		})
		if len(apart) == 0 {
			apart = slices.DeleteFunc(e.layer("product"), func(s string) bool {
				return slices.ContainsFunc(e.serves, func(touched map[string]bool) bool { return touched[s] && touched[db] })
			})
		}
		s := e.one(rng, apart, 0.03, 0.3)
		return world{backend: breaking(db, start, time.Millisecond, refused("5432")).backend, service: throwing(s, start, 1, bug(500)).service}, []string{db, s}
	}},
	{name: "bug beside a cache nobody needs", setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		// The cache is down and everybody copes. One of those services also
		// has a bug, further along the same request.
		var soft []string
		uses := map[string]string{}
		for _, s := range e.layer("core") {
			for i, d := range e.deps[s] {
				if d.kind == depCache && e.share(s) > 0 {
					e.deps[s][i].soft = true
					soft, uses[s] = append(soft, s), d.name
				}
			}
		}
		s := e.one(rng, soft, 0.1, 0.6)
		w := breaking(uses[s], start, time.Millisecond, &failure{kind: "ConnectionError", message: "Error 111 connecting to 10.2.0.8:6379. Connection refused."})
		w.after = func(name string, at time.Time) *failure {
			if name == s && !at.Before(start) {
				return bug(500)
			}
			return nil
		}
		return w, []string{s}
	}},
	{name: "database slow, nothing fails", setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		db := e.one(rng, e.databases, 0.15, 0.6)
		return world{backend: func(_ string, d dep, at time.Time, rng *rand.Rand) (time.Duration, *failure, bool) {
			return 500*time.Millisecond + time.Duration(rng.IntN(300))*time.Millisecond, nil, d.name == db && !at.Before(start)
		}}, []string{db}
	}},
	{name: "service slow, nothing fails", setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		s := e.one(rng, e.layer("core"), 0.15, 0.6)
		return world{service: func(name string, at time.Time, rng *rand.Rand) (time.Duration, *failure) {
			if name == s && !at.Before(start) {
				return 500*time.Millisecond + time.Duration(rng.IntN(300))*time.Millisecond, nil
			}
			return 0, nil
		}}, []string{s}
	}},
	{name: "nothing wrong, the odd error", quiet: true, setup: func(_ *estate, _ *rand.Rand, _ time.Time) (world, []string) {
		return world{}, nil
	}},
	{name: "a client sending bad requests", quiet: true, setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		s := e.one(rng, e.layer("product"), 0, 0.05)
		return throwing(s, start, 1, &failure{message: "validation failed", status: 400}), nil
	}},
	{name: "refusals all day, nothing wrong", quiet: true, setup: func(e *estate, rng *rand.Rand, _ time.Time) (world, []string) {
		return refusing(e, rng, world{}), nil
	}},
	{name: "database down beside refusals all day", setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		db := e.one(rng, e.databases, 0.15, 0.6)
		return refusing(e, rng, breaking(db, start, time.Millisecond, refused("5432"))), []string{db}
	}},
	{name: "bug few meet beside refusals all day", setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		s := e.one(rng, e.layer("domain"), 0.04, 0.12)
		return refusing(e, rng, throwing(s, start, 1, bug(500))), []string{s}
	}},
	{name: "third party hangs beside refusals all day", setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		x := e.one(rng, e.external, 0.05, 0.6)
		return refusing(e, rng, breaking(x, start, 30*time.Second, nil)), []string{x}
	}},
	{name: "a release sends what the others do not", setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		s := e.one(rng, e.layer("domain"), 0.05, 0.3)
		to := e.deps[s][0].name
		return refusing(e, rng, world{refuses: func(caller, callee string, at time.Time) *failure {
			if caller == s && callee == to && !at.Before(start) {
				return &failure{message: "unknown field", status: 422, unforeseen: true}
			}
			return nil
		}}), []string{s}
	}},
	{name: "a release drops a route the others call", setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		shared := slices.DeleteFunc(e.layer("core"), func(s string) bool { return len(e.callersOf(s)) < 3 })
		s := e.one(rng, shared, 0.15, 0.6)
		return refusing(e, rng, world{refuses: func(_, callee string, at time.Time) *failure {
			if callee == s && !at.Before(start) {
				return &failure{message: "no such route", status: 404, unforeseen: true}
			}
			return nil
		}}), []string{s}
	}},
	{name: "database slow, timed out calls unreported", setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		db := e.one(rng, e.databases, 0.15, 0.6)
		return world{mute: true, backend: func(_ string, d dep, at time.Time, rng *rand.Rand) (time.Duration, *failure, bool) {
			return 2500*time.Millisecond + time.Duration(rng.IntN(1500))*time.Millisecond, nil, d.name == db && !at.Before(start)
		}}, []string{db}
	}},
	{name: "service hangs, timed out calls unreported", setup: func(e *estate, rng *rand.Rand, start time.Time) (world, []string) {
		s := e.one(rng, e.layer("core"), 0.15, 0.6)
		return world{mute: true, service: func(name string, at time.Time, _ *rand.Rand) (time.Duration, *failure) {
			if name == s && !at.Before(start) {
				return 5 * time.Second, nil
			}
			return 0, nil
		}}, []string{s}
	}},
}

// refusing is what a public site answers all day: a missing page, an expired
// session, a form filled in wrong. A few services answer most of it, one of
// them deep enough that its callers pass the answer on.
func refusing(e *estate, rng *rand.Rand, w world) world {
	often := map[string]*failure{
		e.one(rng, e.layer("product"), 0, 0.1):    {message: "session expired", status: 401},
		e.one(rng, e.layer("product"), 0, 0.1):    {message: "validation failed", status: 422},
		e.one(rng, e.layer("domain"), 0.05, 0.25): {message: "no such item", status: 404},
	}
	inner := w.service
	w.service = func(name string, at time.Time, rng *rand.Rand) (time.Duration, *failure) {
		if inner != nil {
			if extra, failed := inner(name, at, rng); extra > 0 || failed != nil {
				return extra, failed
			}
		}
		if f := often[name]; f != nil && rng.IntN(3) == 0 {
			return 0, f
		}
		return 0, nil
	}
	return w
}

// oddErrors is what every estate has: about one request in five hundred fails
// for a reason of its own, somewhere.
func oddErrors(e *estate, w world) world {
	inner := w.service
	w.service = func(name string, at time.Time, rng *rand.Rand) (time.Duration, *failure) {
		if inner != nil {
			if extra, failed := inner(name, at, rng); extra > 0 || failed != nil {
				return extra, failed
			}
		}
		if rng.IntN(4000) == 0 {
			return 0, &failure{kind: "ValueError", message: "unexpected end of input", frame: `File "/app/service/parse.py", line 12, in read`, status: 500}
		}
		return 0, nil
	}
	return w
}

type deployLog []model.ChangeEvent

func (l deployLog) Changes(_ context.Context, f model.ChangeFilter) ([]model.ChangeEvent, error) {
	var out []model.ChangeEvent
	for _, c := range l {
		if c.OccurredAt.Before(f.Range.From) || !c.OccurredAt.Before(f.Range.To) || (len(f.Services) > 0 && !slices.Contains(f.Services, c.Service)) {
			continue
		}
		out = append(out, c)
	}
	return out, nil
}

// deploys are the ones every estate has, of services that have nothing to do
// with it, one of them a minute before; and the bad one when that is the outage.
func deploys(e *estate, o outage, truth []string, rng *rand.Rand, env string, start time.Time) deployLog {
	var log deployLog
	add := func(service string, at time.Time) {
		log = append(log, model.ChangeEvent{ID: int64(len(log) + 1), Kind: "deploy", Service: service, Environment: env,
			Version: "v1.1.0", PreviousVersion: "v1.0.0", OccurredAt: at})
	}
	for _, before := range []time.Duration{17 * time.Minute, 9 * time.Minute, time.Minute} {
		if s := e.services[1+rng.IntN(len(e.services)-1)]; !slices.Contains(truth, s) {
			add(s, start.Add(-before))
		}
	}
	if o.name == "bad deploy" {
		add(truth[0], start.Add(-20*time.Second))
	}
	return log
}

type verdict struct {
	outage   outage
	size     int
	seed     uint64
	bare     bool
	lossy    bool
	truth    []string
	named    []string // the candidates, best first
	level    string
	spans    int
	took     time.Duration
	describe string
}

// right is the main problem being one that was broken.
func (v verdict) right() bool {
	if v.outage.quiet {
		return v.level != investigate.CertaintyConclusive
	}
	if v.level == investigate.CertaintyInsufficient || len(v.named) == 0 || !slices.Contains(v.truth, v.named[0]) {
		return false
	}
	if v.outage.both {
		for _, name := range v.truth {
			if !slices.Contains(v.named[:min(3, len(v.named))], name) {
				return false
			}
		}
	}
	return true
}

// misleading is worse than no answer: certain, and wrong.
func (v verdict) misleading() bool {
	return !v.right() && v.level == investigate.CertaintyConclusive
}

func ints(t *testing.T, name string, fallback ...int) []int {
	t.Helper()
	raw := os.Getenv(name)
	if raw == "" {
		return fallback
	}
	var out []int
	for _, field := range strings.Split(raw, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(field))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		out = append(out, n)
	}
	return out
}

func TestAccuracy_TheMainProblemIsTheOneThatWasBroken(t *testing.T) {
	cfg, err := config.Load(os.LookupEnv)
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	client, err := chstore.Connect(t.Context(), cfg.ClickHouse)
	if err != nil {
		t.Fatalf("connect clickhouse: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	only := os.Getenv("PHOENIX_ACCURACY_ONLY")
	run := fmt.Sprintf("accuracy-%d", time.Now().UnixNano())
	sweep(t, client, run)
	var verdicts []verdict
	full := os.Getenv("PHOENIX_ACCURACY_SIZES") != ""
	for _, size := range ints(t, "PHOENIX_ACCURACY_SIZES", 60) {
		for _, seed := range ints(t, "PHOENIX_ACCURACY_SEEDS", 1) {
			for _, o := range outages {
				if only != "" && !slices.ContainsFunc(strings.Split(only, "|"), func(part string) bool { return strings.Contains(o.name, part) }) {
					continue
				}
				if !full {
					verdicts = append(verdicts, verdict{outage: o, size: size, seed: uint64(seed), bare: true, lossy: true})
					continue
				}
				verdicts = append(verdicts,
					verdict{outage: o, size: size, seed: uint64(seed)},
					verdict{outage: o, size: size, seed: uint64(seed), bare: true},
					verdict{outage: o, size: size, seed: uint64(seed), bare: true, lossy: true})
			}
		}
	}

	var group sync.WaitGroup
	// The other packages' tests run at the same time, and some of them watch
	// the clock.
	width := 2
	if full {
		width = min(4, runtime.NumCPU())
	}
	slots := make(chan struct{}, width)
	for i := range verdicts {
		group.Add(1)
		go func() {
			defer group.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			if err := play(t.Context(), client, &verdicts[i], fmt.Sprintf("%s-%03d", run, i)); err != nil {
				t.Errorf("%s, %d services, seed %d: %v", verdicts[i].outage.name, verdicts[i].size, verdicts[i].seed, err)
			}
		}()
	}
	group.Wait()
	if t.Failed() {
		return
	}

	right, misleading, alarmed := 0, 0, 0
	for _, v := range verdicts {
		switch {
		case v.right():
			right++
		case v.outage.quiet:
			alarmed++
		case v.misleading():
			misleading++
		}
	}
	if share := float64(right) / float64(len(verdicts)); share < leastRight {
		t.Errorf("right in %.0f%% of the outages, and it was at least %.0f%%", share*100, leastRight*100)
	}
	// Worse than not knowing, so there is no share of it that is fine.
	if misleading > len(verdicts)/50 {
		t.Errorf("certain and wrong %d times", misleading)
	}
	if alarmed > 0 {
		t.Errorf("named a cause with certainty %d times when nothing was wrong", alarmed)
	}

	table := report(verdicts)
	t.Log("\n" + table)
	if path := os.Getenv("PHOENIX_ACCURACY_REPORT"); path != "" {
		if err := os.WriteFile(path, []byte(table), 0o600); err != nil {
			t.Error(err)
		}
	}
}

// sweep takes a run's companies out of the store when it is over. The store is
// shared with the other packages' tests, and may be a developer's own.
func sweep(t *testing.T, client *chstore.Client, run string) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		rows, err := client.Conn.Query(ctx, `SELECT c.table FROM system.columns AS c
INNER JOIN system.tables AS t ON t.database = c.database AND t.name = c.table
WHERE c.database = ? AND c.name = 'deployment_env' AND endsWith(t.engine, 'MergeTree')`, client.Database)
		if err != nil {
			t.Errorf("sweep: %v", err)
			return
		}
		defer rows.Close()
		for rows.Next() {
			var table string
			if err := rows.Scan(&table); err != nil {
				t.Errorf("sweep: %v", err)
				return
			}
			if err := client.Conn.Exec(ctx, fmt.Sprintf("ALTER TABLE %s.%s DELETE WHERE startsWith(deployment_env, ?)",
				client.Database, table), run); err != nil {
				t.Errorf("sweep %s: %v", table, err)
			}
		}
	})
}

// play breaks one estate, sends what it would have sent and asks the engine.
func play(ctx context.Context, client *chstore.Client, v *verdict, env string) error {
	now := time.Now().UTC()
	start := now.Add(-brokenFor)
	e := newEstate(v.seed, v.size)
	name := 0
	for i, o := range outages {
		if o.name == v.outage.name {
			name = i
		}
	}
	rng := rand.New(rand.NewPCG(v.seed*1000+uint64(name), uint64(v.size)))
	broken, truth := v.outage.setup(e, rng, start)
	v.truth = truth
	log := deploys(e, v.outage, truth, rng, env, start)

	sim := &simulation{estate: e, world: oddErrors(e, broken), rng: rng, env: env, bare: v.bare, lossy: v.lossy,
		ids: rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64()))}
	apart := time.Duration(float64(time.Second) / max(1, float64(v.size)/200))
	for at := start.Add(-calmFor); at.Before(now.Add(-10 * time.Second)); at = at.Add(time.Duration(float64(apart) * (0.5 + rng.Float64()))) {
		sim.request(rng.IntN(len(e.entries)), at)
	}
	v.spans = len(sim.spans)
	// The collector does this before it stores a span.
	model.DefaultHTTPErrorRange.Apply(sim.spans)
	if err := store(ctx, client, sim.spans); err != nil {
		return err
	}

	queries := chstore.NewQueries(client)
	var complaints bytes.Buffer
	engine, err := investigate.New(investigate.Options{
		Logger:    slog.New(slog.NewTextHandler(&complaints, nil)),
		Telemetry: queries, Signals: queries, Origins: queries, Statements: queries, Hosts: queries, Logs: queries, Hotspots: queries, Changes: log,
	})
	if err != nil {
		return err
	}
	began := time.Now()
	result, err := engine.Investigate(ctx, investigate.Request{
		Range: model.TimeRange{From: now.Add(-time.Hour), To: now}, Environment: env, FollowCalls: true, Source: investigate.SourceManual,
	})
	if err != nil {
		return err
	}
	v.took = time.Since(began)
	if complaints.Len() > 0 {
		// The engine carries on without an input it could not read, and so
		// would this, measuring something else than it says.
		return fmt.Errorf("the engine went without: %s", complaints.String())
	}
	if !v.outage.quiet && !strings.Contains(v.outage.name, "nothing fails") && len(result.Issues) == 0 {
		return fmt.Errorf("%d spans were sent and no failure was read back: the harness is broken, not the engine", len(sim.spans))
	}
	v.level = result.Certainty.Level
	v.describe = fmt.Sprintf("      %d events, %d issues, %d calls between components, notes %q, %s\n",
		len(result.Timeline), len(result.Issues), len(result.Graph.Edges), result.Notes, result.Certainty.Reason)
	for i, c := range result.Candidates {
		v.named = append(v.named, c.Component)
		if i < 4 {
			v.describe += fmt.Sprintf("      %-34s %5.1f ", c.Component, c.Score)
			for _, term := range c.Terms {
				v.describe += fmt.Sprintf(" %s=%.0f", term.Name, term.Earned)
			}
			v.describe += "\n"
		}
	}
	return nil
}

// store sends the spans the way the collector does: in the order they end,
// through the graph matcher on a clock of their own, into the same tables.
func store(ctx context.Context, client *chstore.Client, spans []model.Span) error {
	ended := func(s model.Span) time.Time { return s.Timestamp.Add(time.Duration(s.DurationNS)) }
	sort.SliceStable(spans, func(i, j int) bool { return ended(spans[i]).Before(ended(spans[j])) })
	clock := ended(spans[0])
	builder, err := servicegraph.New(servicegraph.Options{Window: 10 * time.Second, MaxPending: 200_000, Now: func() time.Time { return clock }})
	if err != nil {
		return err
	}
	var edges []model.Edge
	expired := clock
	for i := range spans {
		clock = ended(spans[i])
		edges = append(edges, builder.Add(&spans[i])...)
		if clock.Sub(expired) > time.Second {
			edges, expired = append(edges, builder.Expire(clock)...), clock
		}
	}
	const batch = 20_000
	writer, graph := chstore.NewSpanWriter(client), chstore.NewEdgeWriter(client)
	for chunk := range slices.Chunk(spans, batch) {
		if err := writer.WriteSpans(ctx, chunk); err != nil {
			return fmt.Errorf("write spans: %w", err)
		}
	}
	for chunk := range slices.Chunk(edges, batch) {
		if err := graph.WriteEdges(ctx, chunk); err != nil {
			return fmt.Errorf("write edges: %w", err)
		}
	}
	return nil
}

func report(verdicts []verdict) string {
	var b strings.Builder
	named, right, hedged, misleading, quiet, calm := 0, 0, 0, 0, 0, 0
	slowest := time.Duration(0)
	fmt.Fprintln(&b, "| outage | right | runs |\n|---|---|---|")
	for _, o := range outages {
		ok, runs := 0, 0
		for _, v := range verdicts {
			if v.outage.name != o.name {
				continue
			}
			runs++
			slowest = max(slowest, v.took)
			if v.right() {
				ok++
			}
			if o.quiet {
				quiet++
				if v.right() {
					calm++
				}
				continue
			}
			named++
			switch {
			case v.right() && v.level == investigate.CertaintyConclusive:
				right++
			case v.right():
				right++
				hedged++
			case v.misleading():
				misleading++
			}
		}
		if runs > 0 {
			fmt.Fprintf(&b, "| %s | %d | %d |\n", o.name, ok, runs)
		}
	}
	fmt.Fprintf(&b, "\nmain problem right: %d of %d (%d of them said with doubt)\ncertain and wrong: %d\nquiet estates left alone: %d of %d\nslowest answer: %v\n",
		right, named, hedged, misleading, calm, quiet, slowest.Round(time.Millisecond))
	for _, v := range verdicts {
		if !v.right() {
			fmt.Fprintf(&b, "\nWRONG %s · %d services · seed %d · bare=%v lossy=%v · %d spans · %s\n   broke %v\n%s",
				v.outage.name, v.size, v.seed, v.bare, v.lossy, v.spans, v.level, v.truth, v.describe)
		}
	}
	return b.String()
}
