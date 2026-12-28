package investigate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/phoenix-io/phoenix/internal/model"
)

// fakeOrigins hands out the failed requests it was given, as the store would.
type fakeOrigins struct {
	failed  []model.RequestSpan
	err     error
	filters []model.SignalFilter
}

func (f *fakeOrigins) FailedRequests(_ context.Context, filter model.SignalFilter) ([]model.RequestSpan, error) {
	f.filters = append(f.filters, filter)
	return f.failed, f.err
}

func (f *fakeOrigins) SlowMinutes(_ context.Context, filter model.SignalFilter, _ model.TimeRange) ([]model.MinuteOfRequests, error) {
	f.filters = append(f.filters, filter)
	return nil, nil
}

func (f *fakeOrigins) SlowRequests(_ context.Context, filter model.SignalFilter, _ model.TimeRange) ([]model.RequestSpan, error) {
	f.filters = append(f.filters, filter)
	return nil, nil
}

func (f *fakeOrigins) AnsweredBy(_ context.Context, filter model.SignalFilter, _ []string) (map[string]string, error) {
	f.filters = append(f.filters, filter)
	return nil, nil
}

func (f *fakeOrigins) CallOutcomes(_ context.Context, filter model.SignalFilter, _ []string) ([]model.CallOutcome, error) {
	f.filters = append(f.filters, filter)
	return nil, nil
}

// brokeAt is one request that failed in a service because of what it called.
func brokeAt(trace, service, dependency string, when time.Time) []model.RequestSpan {
	return []model.RequestSpan{
		{TraceID: trace, SpanID: "1", Service: service, Inbound: true, Failed: true, Start: when, Duration: 20 * time.Millisecond},
		{TraceID: trace, SpanID: "2", ParentSpanID: "1", Service: service, Component: dependency, Outbound: true, Failed: true,
			Start: when, Duration: 10 * time.Millisecond},
	}
}

// A stray error half an hour earlier is the first failure of the window. The
// requests that failed since say what the problem is.
func TestInvestigate_AStrayErrorIsNotWhereItStarted(t *testing.T) {
	store := &fakeStore{topology: checkoutTopology()}
	spans := brokeAt("stray", "gateway", "smtp", at(0))
	stray := event(at(0), model.EventError, "gateway", "", "stray")
	store.events = append(store.events, stray)
	for i := range 12 {
		trace := fmt.Sprintf("t%02d", i)
		spans = append(spans, brokeAt(trace, "order", "postgres", at(5))...)
		store.events = append(store.events, event(at(5), model.EventDependencyFailure, "order", "postgres", trace))
	}
	result, err := newEngine(t, store, func(o *Options) { o.Origins = &fakeOrigins{failed: spans} }).
		Investigate(context.Background(), Request{Range: window()})
	if err != nil {
		t.Fatal(err)
	}
	if result.RootCause == nil || result.RootCause.Component != "postgres" {
		t.Fatalf("root cause %+v", result.RootCause)
	}
	if result.FirstBad == nil || result.FirstBad.Event.TraceID == "stray" {
		t.Errorf("it started at %+v", result.FirstBad)
	}
	if !slices.ContainsFunc(result.Timeline, func(e model.SignalEvent) bool { return e.TraceID == "stray" }) {
		t.Error("the stray error was dropped from the timeline")
	}
}

// Something scores best in any hour. With two failed requests behind it, that
// is not an answer to be sure of.
func TestInvestigate_AHandfulOfFailuresIsNotCertain(t *testing.T) {
	store := &fakeStore{topology: checkoutTopology()}
	var spans []model.RequestSpan
	for i := range 2 {
		trace := fmt.Sprintf("t%02d", i)
		spans = append(spans, brokeAt(trace, "order", "postgres", at(5))...)
		store.events = append(store.events, event(at(5), model.EventDependencyFailure, "order", "postgres", trace))
	}
	ask := func(opts ...func(*Options)) Certainty {
		result, err := newEngine(t, store, opts...).Investigate(context.Background(), Request{Range: window()})
		if err != nil {
			t.Fatal(err)
		}
		return result.Certainty
	}
	if got := ask(); got.Level != CertaintyConclusive {
		t.Skipf("without the requests the same evidence is only %s: nothing to hold back", got.Level)
	}
	if got := ask(func(o *Options) { o.Origins = &fakeOrigins{failed: spans} }); got.Level == CertaintyConclusive {
		t.Errorf("certain on two requests: %s", got.Reason)
	}
}

func TestInvestigate_WithoutTheRequestsItStillAnswersAndSaysSo(t *testing.T) {
	store := &fakeStore{topology: checkoutTopology()}
	for i := range 5 {
		store.events = append(store.events, event(at(5), model.EventDependencyFailure, "order", "postgres", fmt.Sprintf("t%d", i)))
	}
	result, err := newEngine(t, store, func(o *Options) { o.Origins = &fakeOrigins{err: errors.New("down")} }).
		Investigate(context.Background(), Request{Range: window()})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Candidates) == 0 {
		t.Error("no answer at all")
	}
	if !slices.ContainsFunc(result.Notes, func(n string) bool { return strings.Contains(n, "where each of them broke") }) {
		t.Errorf("notes %q do not say what was missing", result.Notes)
	}
}

// Every read is held to what the caller may see, and a request that ends at a
// service they may not see does not tell them its name.
func TestInvestigate_FollowingRequestsStaysInsideTheScope(t *testing.T) {
	store := &fakeStore{topology: model.Topology{Edges: []model.TopologyEdge{{Client: "order", Server: "postgres"}}}}
	origins := &fakeOrigins{}
	for i := range 12 {
		trace := fmt.Sprintf("t%02d", i)
		origins.failed = append(origins.failed, brokeAt(trace, "order", "secret-ledger", at(5))...)
		store.events = append(store.events, event(at(5), model.EventDependencyFailure, "order", "secret-ledger", trace))
	}
	result, err := newEngine(t, store, func(o *Options) { o.Origins = origins }).
		Investigate(context.Background(), Request{Range: window(), AllowedServices: []string{"order"}})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "secret-ledger") {
		t.Error("the answer names a service the caller may not see")
	}
	if len(origins.filters) < 4 {
		t.Fatalf("only %d reads", len(origins.filters))
	}
	for i, filter := range origins.filters {
		if !slices.Equal(filter.AllowedServices, []string{"order"}) {
			t.Errorf("read %d was allowed %v", i, filter.AllowedServices)
		}
	}
}
