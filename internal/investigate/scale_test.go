package investigate

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/phoenix-io/phoenix/internal/model"
)

// The estate this product is for: a hundred and more services over a few shared
// ones, where one database failing makes every one of them report errors.
//
// Events are stamped the way the store stamps them, by when the span started.
// In one request the gateway starts first and the database last, so the order
// of the timestamps is the reverse of the order of the failures.

const (
	estateServices = 120
	estateRoot     = "orders-db"
)

func estate() model.Topology {
	topology := model.Topology{}
	add := func(client, server, connection string) {
		topology.Edges = append(topology.Edges, edge(client, server, connection))
	}
	for i := range 10 {
		add("gateway", fmt.Sprintf("edge-%02d", i), "http")
	}
	for i := range estateServices {
		add(fmt.Sprintf("edge-%02d", i%10), fmt.Sprintf("svc-%03d", i), "http")
		add(fmt.Sprintf("svc-%03d", i), "orders", "grpc")
	}
	add("orders", estateRoot, "db")
	add("mailer", "smtp", "external")
	seen := map[string]bool{}
	for _, e := range topology.Edges {
		for _, name := range []string{e.Client, e.Server} {
			if !seen[name] {
				seen[name] = true
				topology.Nodes = append(topology.Nodes, node(name, model.NodeService))
			}
		}
	}
	return topology
}

// failingRequests is n requests that went all the way down and failed there.
// Each span fails when the one below it does, so all five end together.
func failingRequests(n int, from time.Time, apart time.Duration) []model.SignalEvent {
	events := make([]model.SignalEvent, 0, n*5)
	for i := range n {
		started := from.Add(time.Duration(i) * apart)
		service := i % estateServices
		trace := fmt.Sprintf("trace-%05d", i)
		for depth, span := range []struct {
			kind                model.EventType
			service, dependency string
		}{
			{model.EventError, "gateway", ""},
			{model.EventError, fmt.Sprintf("edge-%02d", service%10), ""},
			{model.EventError, fmt.Sprintf("svc-%03d", service), ""},
			{model.EventError, "orders", ""},
			{model.EventDependencyFailure, "orders", estateRoot},
		} {
			e := event(started.Add(time.Duration(depth)*4*time.Millisecond), span.kind, span.service, span.dependency, trace)
			e.DurationNS = uint64((50 - 4*depth) * int(time.Millisecond))
			events = append(events, e)
		}
	}
	return events
}

func investigateEstate(t *testing.T, events []model.SignalEvent) Investigation {
	t.Helper()
	return investigateOver(t, estate(), events)
}

func investigateOver(t *testing.T, topology model.Topology, events []model.SignalEvent) Investigation {
	t.Helper()
	sort.SliceStable(events, func(i, j int) bool { return events[i].Timestamp.Before(events[j].Timestamp) })
	store := &fakeStore{topology: topology, events: events}
	engine, err := New(Options{Telemetry: store, Signals: store, Now: func() time.Time { return origin.Add(10 * time.Minute) }})
	if err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	result, err := engine.Investigate(context.Background(), Request{Range: window(), Environment: "production"})
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("reasoning over %d events took %v", len(events), took)
	}
	return result
}

// led is how many components the causal links reach from one.
func led(result Investigation, from string) int {
	next := map[string][]string{}
	for _, e := range result.Graph.Edges {
		if e.Type.Causal() {
			next[e.SourceComponent] = append(next[e.SourceComponent], e.TargetComponent)
		}
	}
	seen := map[string]bool{from: true}
	for queue := []string{from}; len(queue) > 0; queue = queue[1:] {
		for _, to := range next[queue[0]] {
			if !seen[to] {
				seen[to] = true
				queue = append(queue, to)
			}
		}
	}
	return len(seen) - 1
}

func TestScale_OneDatabaseBreaksAHundredAndThirtyServices(t *testing.T) {
	for _, tc := range []struct {
		name  string
		n     int
		apart time.Duration
	}{
		{"slowly", 130, 900 * time.Millisecond},
		{"all at once", 2000, 5 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := investigateEstate(t, failingRequests(tc.n, at(0), tc.apart))
			if result.RootCause == nil || result.RootCause.Component != estateRoot {
				t.Fatalf("root cause %+v\n%s", result.RootComponent(), describeCandidates(result))
			}
			if result.Certainty.Level != CertaintyConclusive {
				t.Errorf("certainty %s: %s", result.Certainty.Level, result.Certainty.Reason)
			}
			// The gateway, ten edges, the services and orders.
			if got, want := led(result, estateRoot), 1+10+estateServices+1; got != want {
				t.Errorf("%d of the %d failing services are tied to the cause", got, want)
			}
		})
	}
}

// A mail server failing on its own must not be tied to the database, nor hide it.
func TestScale_AnUnrelatedFailureStaysApart(t *testing.T) {
	events := failingRequests(130, at(0), 900*time.Millisecond)
	for i := range 20 {
		events = append(events, event(at(i*5), model.EventDependencyFailure, "mailer", "smtp", fmt.Sprintf("mail-%d", i)))
	}
	result := investigateEstate(t, events)
	if result.RootComponent() != estateRoot {
		t.Errorf("root cause %q\n%s", result.RootComponent(), describeCandidates(result))
	}
	for _, e := range result.Graph.Edges {
		if e.Type.Causal() && (e.SourceComponent == "smtp") != (e.TargetComponent == "smtp") {
			t.Errorf("%s was tied to %s", e.SourceComponent, e.TargetComponent)
		}
	}
}

// Something small has been failing all along, loudly, when the database goes.
// It is first and it fills the sample, and it explains two components out of
// a hundred and thirty.
func TestScale_AnOlderNoisierFailureDoesNotHideTheCause(t *testing.T) {
	events := failingRequests(2000, at(0), 5*time.Millisecond)
	for i := range 3000 {
		events = append(events, event(at(-300).Add(time.Duration(i)*100*time.Millisecond),
			model.EventDependencyFailure, "mailer", "smtp", fmt.Sprintf("mail-%d", i)))
	}
	result := investigateEstate(t, events)
	if result.RootComponent() != estateRoot {
		t.Errorf("root cause %q\n%s", result.RootComponent(), describeCandidates(result))
	}
	if got, want := led(result, estateRoot), 1+10+estateServices+1; got != want {
		t.Errorf("%d of the %d failing services are tied to the cause", got, want)
	}
}

// Hosts disagree about the time. Whoever's clock is behind must not become the
// cause.
func TestScale_ASkewedClockDoesNotMoveTheCause(t *testing.T) {
	events := failingRequests(130, at(0), 900*time.Millisecond)
	for i := range events {
		if events[i].Service == "gateway" {
			events[i].Timestamp = events[i].Timestamp.Add(-3 * time.Second)
			events[i] = events[i].DeriveID()
		}
	}
	result := investigateEstate(t, events)
	if result.RootComponent() != estateRoot || result.Certainty.Level != CertaintyConclusive {
		t.Errorf("root cause %q, %s\n%s", result.RootComponent(), result.Certainty.Level, describeCandidates(result))
	}
}

// Seconds into an outage the map has not drawn the call to the database yet.
// The failed calls name it, and that is enough.
func TestScale_TheCauseIsFoundBeforeTheMapDrawsIt(t *testing.T) {
	topology := estate()
	topology.Edges = slices.DeleteFunc(topology.Edges, func(e model.TopologyEdge) bool { return e.Server == estateRoot })
	result := investigateOver(t, topology, failingRequests(130, at(0), 900*time.Millisecond))
	if result.RootComponent() != estateRoot || result.Certainty.Level != CertaintyConclusive {
		t.Errorf("root cause %q, %s\n%s", result.RootComponent(), result.Certainty.Level, describeCandidates(result))
	}
}
