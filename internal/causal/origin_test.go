package causal

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/phoenix-io/phoenix/internal/model"
)

var noon = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

// span writes one span down: who, under what, and when in milliseconds.
type span struct {
	id, parent string
	service    string
	calls      string // set on an outbound span
	from, to   int
	failed     bool
	status     uint16
	exception  string
}

func requestOf(trace string, spans ...span) []model.RequestSpan {
	out := make([]model.RequestSpan, len(spans))
	for i, s := range spans {
		out[i] = model.RequestSpan{
			TraceID: trace, SpanID: s.id, ParentSpanID: s.parent, Service: s.service, Component: s.calls,
			Inbound: s.calls == "", Outbound: s.calls != "", Failed: s.failed,
			Start: noon.Add(time.Duration(s.from) * time.Millisecond), Duration: time.Duration(s.to-s.from) * time.Millisecond,
			HTTPStatus: s.status, Exception: s.exception,
		}
	}
	return out
}

func TestFollowFailures(t *testing.T) {
	for _, c := range []struct {
		name  string
		spans []span
		want  string
	}{
		{"down to the database that refused", []span{
			{id: "1", service: "gateway", from: 0, to: 30, failed: true},
			{id: "2", parent: "1", service: "gateway", calls: "orders", from: 1, to: 29, failed: true, status: 500},
			{id: "3", parent: "2", service: "orders", from: 2, to: 28, failed: true},
			{id: "4", parent: "3", service: "orders", calls: "orders-db", from: 3, to: 27, failed: true, exception: "OperationalError"},
		}, "orders-db"},
		{"a service whose calls all worked failed on its own", []span{
			{id: "1", service: "gateway", from: 0, to: 30, failed: true},
			{id: "2", parent: "1", service: "gateway", calls: "orders", from: 1, to: 29, failed: true, status: 500},
			{id: "3", parent: "2", service: "orders", from: 2, to: 28, failed: true, exception: "KeyError"},
			{id: "4", parent: "3", service: "orders", calls: "orders-db", from: 3, to: 27},
		}, "orders"},
		{"a caller that gave up on a slow query two services down", []span{
			{id: "1", service: "gateway", from: 0, to: 2001, failed: true},
			{id: "2", parent: "1", service: "gateway", calls: "orders", from: 0, to: 2000, failed: true, exception: "TimeoutError"},
			{id: "3", parent: "2", service: "orders", from: 1, to: 3010},
			{id: "4", parent: "3", service: "orders", calls: "cache", from: 2, to: 5},
			{id: "5", parent: "3", service: "orders", calls: "orders-db", from: 6, to: 3000},
		}, "orders-db"},
		{"a caller that gave up on a service busy with itself", []span{
			{id: "1", service: "gateway", from: 0, to: 2001, failed: true},
			{id: "2", parent: "1", service: "gateway", calls: "orders", from: 0, to: 2000, failed: true, exception: "TimeoutError"},
			{id: "3", parent: "2", service: "orders", from: 1, to: 5010},
			{id: "4", parent: "3", service: "orders", calls: "orders-db", from: 5000, to: 5004},
		}, "orders"},
		{"a retry that worked did not break the request", []span{
			{id: "1", service: "orders", from: 0, to: 40, failed: true, exception: "KeyError"},
			{id: "2", parent: "1", service: "orders", calls: "orders-db", from: 1, to: 5, failed: true, exception: "OperationalError"},
			{id: "3", parent: "1", service: "orders", calls: "orders-db", from: 6, to: 10},
		}, "orders"},
		{"a failure it carried on after did not either", []span{
			{id: "1", service: "orders", from: 0, to: 40, failed: true, exception: "KeyError"},
			{id: "2", parent: "1", service: "orders", calls: "cache", from: 1, to: 5, failed: true, exception: "ConnectionError"},
			{id: "3", parent: "1", service: "orders", calls: "orders-db", from: 1, to: 20},
		}, "orders"},
		{"the same error passed on is still the dependency's", []span{
			{id: "1", service: "orders", from: 0, to: 40, failed: true, exception: "ConnectionError"},
			{id: "2", parent: "1", service: "orders", calls: "cache", from: 1, to: 5, failed: true, exception: "ConnectionError"},
			{id: "3", parent: "1", service: "orders", calls: "orders-db", from: 1, to: 20},
		}, "cache"},
		{"through the work a service does in between", []span{
			{id: "1", service: "orders", from: 0, to: 40, failed: true},
			{id: "3", parent: "2", service: "orders", calls: "orders-db", from: 2, to: 30, failed: true},
		}, "orders-db"},
		{"over a span that was lost", []span{
			{id: "1", service: "gateway", from: 0, to: 30, failed: true},
			{id: "3", parent: "2", service: "orders", from: 2, to: 28, failed: true},
			{id: "4", parent: "3", service: "orders", calls: "orders-db", from: 3, to: 27, failed: true},
		}, "orders-db"},
		{"a caller that gave up and never reported the call", []span{
			{id: "1", service: "shop", from: 0, to: 10400, failed: true, status: 500, exception: "ResourceAccessException"},
			{id: "3", parent: "2", service: "orders", from: 100, to: 47000},
			{id: "4", parent: "3", service: "orders", calls: "orders-db", from: 200, to: 46900},
		}, "orders-db"},
		{"the same when the one it waited for failed later", []span{
			{id: "1", service: "shop", from: 0, to: 10400, failed: true, status: 500, exception: "ResourceAccessException"},
			{id: "3", parent: "2", service: "orders", from: 400, to: 54000, failed: true, status: 500, exception: "CannotCreateTransactionException"},
			{id: "4", parent: "3", service: "orders", calls: "cache", from: 51000, to: 51300},
		}, "orders"},
		{"every caller on the way gave up and none reported it", []span{
			{id: "1", service: "gateway", from: 0, to: 2002, failed: true, status: 504},
			{id: "3", parent: "2", service: "shop", from: 1, to: 2005, failed: true, status: 504},
			{id: "5", parent: "4", service: "orders", from: 3, to: 3010},
			{id: "6", parent: "5", service: "orders", calls: "orders-db", from: 4, to: 3000},
		}, "orders-db"},
		{"work left running by a service that failed at once is not what it waited for", []span{
			{id: "1", service: "shop", from: 0, to: 1000, failed: true, status: 500, exception: "KeyError"},
			{id: "3", parent: "2", service: "mailer", from: 990, to: 5000},
		}, "shop"},
		{"a refused request is the mistake of whoever sent it", []span{
			{id: "1", service: "orders", from: 0, to: 30, failed: true},
			{id: "2", parent: "1", service: "orders", calls: "payments.example", from: 1, to: 20, failed: true, status: 401},
		}, "orders"},
		{"also when the one that refused it marks its answer failed", []span{
			{id: "1", service: "gateway", from: 0, to: 40, failed: true, status: 500},
			{id: "2", parent: "1", service: "gateway", calls: "orders", from: 1, to: 39, failed: true, status: 500},
			{id: "3", parent: "2", service: "orders", from: 2, to: 38, failed: true, status: 500},
			{id: "4", parent: "3", service: "orders", calls: "stock", from: 3, to: 20, failed: true, status: 422},
			{id: "5", parent: "4", service: "stock", from: 4, to: 19, failed: true, status: 422},
		}, "orders"},
		{"a refusal is followed to the failure behind it", []span{
			{id: "1", service: "gateway", from: 0, to: 40, failed: true, status: 401},
			{id: "2", parent: "1", service: "gateway", calls: "sessions", from: 1, to: 39, failed: true, status: 500},
			{id: "3", parent: "2", service: "sessions", from: 2, to: 38, failed: true, status: 500},
			{id: "4", parent: "3", service: "sessions", calls: "sessions-db", from: 3, to: 37, failed: true, exception: "OperationalError"},
		}, "sessions-db"},
		{"a refusal that came after the caller had given up was not the answer", []span{
			{id: "1", service: "gateway", from: 0, to: 2001, failed: true, status: 504},
			{id: "2", parent: "1", service: "gateway", calls: "orders", from: 0, to: 2000, failed: true, exception: "TimeoutError"},
			{id: "3", parent: "2", service: "orders", from: 1, to: 5010, failed: true, status: 404},
			{id: "4", parent: "3", service: "orders", calls: "orders-db", from: 2, to: 5000},
		}, "orders-db"},
		{"the same with the call between them lost", []span{
			{id: "1", service: "orders", from: 0, to: 30, failed: true, status: 500, exception: "KeyError"},
			{id: "3", parent: "2", service: "stock", from: 1, to: 20, failed: true, status: 422},
		}, "orders"},
		{"being told to slow down is not", []span{
			{id: "1", service: "orders", from: 0, to: 30, failed: true},
			{id: "2", parent: "1", service: "orders", calls: "payments.example", from: 1, to: 20, failed: true, status: 429},
		}, "payments.example"},
	} {
		t.Run(c.name, func(t *testing.T) {
			found := FollowFailures(requestOf("t", c.spans...))
			if len(found) != 1 || found[0].Component != c.want {
				t.Fatalf("broke at %+v, want one break at %s", found, c.want)
			}
		})
	}
}

// A call that failed under a service that answered anyway is not a failed request.
func TestFollowFailures_AToleratedFailureIsNone(t *testing.T) {
	found := FollowFailures(requestOf("t",
		span{id: "1", service: "orders", from: 0, to: 30},
		span{id: "2", parent: "1", service: "orders", calls: "cache", from: 1, to: 5, failed: true},
	))
	if len(found) != 0 {
		t.Fatalf("found %+v", found)
	}
}

// A page that is not there and a form filled in wrong are answers. Phoenix counts
// them as errors, and nothing broke.
func TestFollowFailures_ARefusalIsNone(t *testing.T) {
	found := FollowFailures(requestOf("t",
		span{id: "1", service: "gateway", from: 0, to: 30, failed: true, status: 404},
		span{id: "2", parent: "1", service: "gateway", calls: "orders", from: 1, to: 29, failed: true, status: 404},
		span{id: "3", parent: "2", service: "orders", from: 2, to: 28, failed: true, status: 404},
		span{id: "4", parent: "3", service: "orders", calls: "orders-db", from: 3, to: 27},
	))
	if len(found) != 0 {
		t.Fatalf("found %+v", found)
	}
}

func TestFollowWaits(t *testing.T) {
	found := FollowWaits(requestOf("t",
		span{id: "1", service: "gateway", from: 0, to: 700},
		span{id: "2", parent: "1", service: "gateway", calls: "orders", from: 1, to: 690},
		span{id: "3", parent: "2", service: "orders", from: 2, to: 688},
		span{id: "4", parent: "3", service: "orders", calls: "orders-db", from: 3, to: 640},
	))
	if len(found) != 1 || found[0].Component != "orders-db" || !slices.Equal(found[0].Services, []string{"gateway", "orders"}) {
		t.Fatalf("found %+v", found)
	}
}

func breaksAt(n int, b Break) []Break {
	out := make([]Break, n)
	for i := range out {
		out[i] = b
		out[i].TraceID = fmt.Sprintf("%s-%s-%d", b.Entry, b.Component, i)
		if out[i].At.IsZero() {
			out[i].At = noon.Add(time.Duration(i) * time.Second)
		}
	}
	return out
}

func topOrigin(t *testing.T, in OriginInput) Origin {
	t.Helper()
	origins := Origins(in)
	if len(origins) == 0 {
		t.Fatal("no origin was found")
	}
	return origins[0]
}

// A password that expired fails one caller of a database everybody else is using.
func TestOrigins_ADependencyThatServesTheOthersIsNotBroken(t *testing.T) {
	in := OriginInput{
		Breaks: breaksAt(20, Break{Entry: "gateway", Component: "main-db", Caller: "billing", Failed: true}),
		Outcomes: []model.CallOutcome{
			{Caller: "billing", Component: "main-db", Minute: noon, Calls: 20, Errors: 20},
			{Caller: "orders", Component: "main-db", Minute: noon, Calls: 40},
		},
	}
	if got := topOrigin(t, in); got.Component != "billing" {
		t.Errorf("blamed %s for billing's own trouble", got.Component)
	}
	// The others not having called it at the time proves nothing.
	in.Outcomes[1].Calls = 2
	if got := topOrigin(t, in); got.Component != "main-db" {
		t.Errorf("two calls cleared the database: blamed %s", got.Component)
	}
	// One query in ten fails, and the others were lucky so far: one failure
	// where four were due happens too often to clear anybody.
	in.Outcomes[0].Errors, in.Outcomes[1].Calls, in.Outcomes[1].Errors = 2, 40, 1
	if got := topOrigin(t, in); got.Component != "main-db" {
		t.Errorf("luck cleared the database: blamed %s", got.Component)
	}
	in.Outcomes[0].Errors, in.Outcomes[1].Calls, in.Outcomes[1].Errors = 20, 40, 35
	if got := topOrigin(t, in); got.Component != "main-db" {
		t.Errorf("a database failing everybody was cleared: blamed %s", got.Component)
	}
}

// A service that refuses one caller was sent something wrong. One that refuses
// everybody has changed what it takes.
func TestOrigins_ARefusalIsTheCallersUnlessEverybodyIsRefused(t *testing.T) {
	in := OriginInput{
		Breaks: breaksAt(20, Break{Entry: "gateway", Component: "cart", RefusedBy: "stock.shop.svc", Failed: true}),
		Names:  map[string]string{"stock.shop.svc": "stock"},
		Outcomes: []model.CallOutcome{
			{Caller: "cart", Component: "stock.shop.svc", Minute: noon, Calls: 20, Errors: 20},
			{Caller: "orders", Component: "stock.shop.svc", Minute: noon, Calls: 40, Errors: 1},
		},
	}
	if got := topOrigin(t, in); got.Component != "cart" {
		t.Errorf("blamed %s for what only cart got wrong", got.Component)
	}
	in.Outcomes[1].Errors = 40
	if got := topOrigin(t, in); got.Component != "stock" {
		t.Errorf("blamed %s, and stock refuses everybody", got.Component)
	}
	// Nobody else to compare with: whoever sent it is where to look first.
	in.Outcomes = in.Outcomes[:1]
	if got := topOrigin(t, in); got.Component != "cart" {
		t.Errorf("blamed %s with nobody to compare with", got.Component)
	}
}

// The trace stops where a service does not pass it on; that service's own
// requests carry on from there, and it is known there by another name.
func TestOrigins_ABrokenTraceIsPickedUpOnTheOtherSide(t *testing.T) {
	got := topOrigin(t, OriginInput{
		Breaks: append(
			breaksAt(10, Break{Entry: "gateway", Component: "orders.shop.svc", Caller: "cart", Failed: true}),
			breaksAt(9, Break{Entry: "orders", Component: "orders-db", Caller: "orders", Failed: true})...),
		Names: map[string]string{"orders.shop.svc": "orders"},
	})
	if got.Component != "orders-db" || got.Requests != 19 {
		t.Errorf("got %s with %d requests, want orders-db with all 19", got.Component, got.Requests)
	}
}

func TestOrigins_WhatFailedAllAlongDidNotStartIt(t *testing.T) {
	old := breaksAt(40, Break{Entry: "reports", Component: "reports"})
	for i := range old {
		old[i].At = noon.Add(time.Duration(i) * time.Minute)
	}
	fresh := breaksAt(5, Break{Entry: "gateway", Component: "orders-db", Caller: "orders", Failed: true, At: noon.Add(35 * time.Minute)})
	in := OriginInput{
		Breaks: append(old, fresh...),
		Window: model.TimeRange{From: noon, To: noon.Add(40 * time.Minute)},
	}
	if got := topOrigin(t, in); got.Component != "reports" {
		t.Fatalf("with no start to compare with, most is most: got %s", got.Component)
	}
	in.Start = noon.Add(34 * time.Minute)
	if got := topOrigin(t, in); got.Component != "orders-db" || got.Share != 1 {
		t.Errorf("got %s at %.2f, want orders-db for everything that started then", got.Component, got.Share)
	}
}

func TestOrigins_AHiddenNameIsNotTold(t *testing.T) {
	origins := Origins(OriginInput{
		Breaks:  breaksAt(10, Break{Entry: "cart", Component: "payroll", Caller: "cart", Failed: true}),
		Visible: func(name string) bool { return name != "payroll" },
	})
	if len(origins) != 0 {
		t.Errorf("told %+v", origins)
	}
}

func TestSlowMinutes(t *testing.T) {
	minutes := func(shares ...uint64) []model.MinuteOfRequests {
		out := make([]model.MinuteOfRequests, len(shares))
		for i, slow := range shares {
			out[i] = model.MinuteOfRequests{Minute: noon.Add(time.Duration(i) * time.Minute), Requests: 100, Slow: slow}
		}
		return out
	}
	for _, c := range []struct {
		name          string
		window, usual []model.MinuteOfRequests
		want          int
	}{
		{"a few slow ones every minute are how it always is", minutes(8, 7, 9, 8, 7, 9), minutes(8, 8, 8), 0},
		{"three minutes stand out", minutes(1, 0, 1, 1, 30, 40, 35), nil, 3},
		{"slow from end to end, and it was not before", minutes(30, 35, 40), minutes(1, 0, 1), 3},
		{"slow from end to end, with nothing to compare", minutes(30, 35, 40), nil, 0},
		{"one slow request is one slow request", []model.MinuteOfRequests{{Minute: noon, Requests: 1, Slow: 1}}, nil, 0},
	} {
		if got := SlowMinutes(c.window, c.usual); len(got) != c.want {
			t.Errorf("%s: %d minutes, want %d", c.name, len(got), c.want)
		}
	}
}

// The requests that broke before the alert fired are what it fired for.
func TestOriginsKeepWhatBrokeBeforeTheAlert(t *testing.T) {
	alert := noon
	window := model.TimeRange{From: alert.Add(-29 * time.Minute), To: alert.Add(time.Minute)}
	var breaks []Break
	add := func(component string, from time.Time, every time.Duration, n int) {
		for i := range n {
			breaks = append(breaks, Break{TraceID: fmt.Sprintf("%s-%d", component, i), Entry: "shop", Component: component, At: from.Add(time.Duration(i) * every)})
		}
	}
	add("bank-api", alert.Add(-4*time.Minute), 3*time.Second, 40)
	add("old-report", window.From, time.Minute, 30)

	got := Origins(OriginInput{Breaks: breaks, Window: window, Start: alert})
	if len(got) != 1 || got[0].Component != "bank-api" || got[0].Share != 1 {
		t.Fatalf("origins = %+v, want bank-api alone", got)
	}
}
