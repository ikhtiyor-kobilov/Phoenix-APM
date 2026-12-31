package alerting_test

import (
	"context"
	"testing"
	"time"

	"github.com/phoenix-io/phoenix/internal/alerting"
	"github.com/phoenix-io/phoenix/internal/model"
)

// One service name usually runs in several environments. A rule names one, and
// what the others do is not its business.

func inEnvironment(env string, summary model.ServiceSummary) model.ServiceSummary {
	summary.Environments = []string{env}
	return summary
}

func errorRule() alerting.Rule {
	rule := latencyRule()
	rule.Definition = alerting.Definition{Metric: alerting.MetricErrorRate, Comparator: alerting.Above, Threshold: 0.05}
	return rule
}

func tick(t *testing.T, h *harness) {
	t.Helper()
	if err := h.runner.Tick(context.Background()); err != nil {
		t.Fatalf("Tick: %v", err)
	}
}

// Production stopped twenty minutes ago and staging is still sending: the
// outage the rule was written for, which staging's telemetry used to hide.
func TestHeartbeat_AnotherEnvironmentIsNotASignOfLife(t *testing.T) {
	h := newHarness(t, []alerting.Rule{heartbeatRule(10 * time.Minute)}, func(o *alerting.RunnerOptions) {
		o.Sightings = &fakeSightings{entries: []model.ServiceRegistryEntry{
			{Service: "checkout", Environment: "production", LastSeenAt: time.Date(2026, 9, 3, 11, 40, 0, 0, time.UTC)},
			{Service: "checkout", Environment: "staging", LastSeenAt: time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)},
		}}
	})
	h.series.services = []model.ServiceSummary{
		inEnvironment("staging", serviceAt("checkout", time.Millisecond, 100, *h.clock)),
	}
	tick(t, h)
	if len(h.store.saved) != 1 || h.store.saved[0].Phase != alerting.PhaseFiring {
		t.Errorf("states = %+v, want production's silence firing", h.store.saved)
	}
}

func TestThreshold_AnotherEnvironmentsFailuresDoNotFire(t *testing.T) {
	h := newHarness(t, []alerting.Rule{errorRule()}, nil)
	h.series.services = []model.ServiceSummary{
		inEnvironment("staging", model.ServiceSummary{Name: "checkout", LastSeen: *h.clock, RED: red(100, 50, 0)}),
		inEnvironment("production", model.ServiceSummary{Name: "checkout", LastSeen: *h.clock, RED: red(100, 0, 0)}),
	}
	// The order the store happens to answer in must not decide it.
	for range 2 {
		tick(t, h)
		h.series.services[0], h.series.services[1] = h.series.services[1], h.series.services[0]
	}
	if messages := h.sender.all(); len(messages) != 0 {
		t.Errorf("messages = %+v, want none: production is healthy", messages)
	}
}

// Every read a health rule makes is of the rule's own environment.
func TestHealthRules_ReadOnlyTheirOwnEnvironment(t *testing.T) {
	relative := func(scope alerting.Scope) alerting.Rule {
		rule := healthRule(scope)
		rule.Environment = "staging"
		rule.Definition.Critical = &alerting.Criteria{Match: alerting.MatchAny, Conditions: []alerting.Condition{
			{Metric: alerting.MetricErrorRate, Comparator: alerting.Above, Threshold: 2, Relative: true},
		}}
		return rule
	}
	txs, backends := &fakeTransactions{}, &fakeBackends{}
	h := newHarness(t, []alerting.Rule{relative(alerting.ScopeTransaction), relative(alerting.ScopeDatabase)},
		func(o *alerting.RunnerOptions) { o.Transactions, o.Backends = txs, backends })
	tick(t, h)

	if len(txs.filters) != 2 || len(backends.filters) != 2 {
		t.Fatalf("reads = %d and %d, want the window and the hour before of each", len(txs.filters), len(backends.filters))
	}
	for _, f := range txs.filters {
		if f.Environment != "staging" {
			t.Errorf("transactions read for %q, want staging", f.Environment)
		}
	}
	for _, f := range backends.filters {
		if f.Environment != "staging" {
			t.Errorf("databases read for %q, want staging", f.Environment)
		}
	}
}

func TestHealthRule_AnotherEnvironmentsFailuresDoNotFire(t *testing.T) {
	rule := healthRule(alerting.ScopeService)
	rule.Environment = "production"
	h := newHarness(t, []alerting.Rule{rule}, nil)
	h.series.services = []model.ServiceSummary{
		inEnvironment("production", model.ServiceSummary{Name: "checkout", LastSeen: *h.clock, RED: red(100, 0, 0)}),
		inEnvironment("staging", model.ServiceSummary{Name: "checkout", LastSeen: *h.clock, RED: red(100, 90, 0)}),
	}
	tick(t, h)
	if messages := h.sender.all(); len(messages) != 0 {
		t.Errorf("messages = %+v, want none: production is healthy", messages)
	}
}

// Most services never set deployment.environment. The registry files them under
// production and their automatic rules name it, so production's rules are about
// them; no other environment's are.
func TestThreshold_TelemetryWithNoEnvironmentIsProductions(t *testing.T) {
	for environment, want := range map[string]int{"production": 1, "staging": 0} {
		rule := errorRule()
		rule.Environment = environment
		h := newHarness(t, []alerting.Rule{rule}, nil)
		h.series.services = []model.ServiceSummary{
			inEnvironment("", model.ServiceSummary{Name: "checkout", LastSeen: *h.clock, RED: red(100, 50, 0)}),
		}
		tick(t, h)
		if got := len(h.sender.all()); got != want {
			t.Errorf("a rule for %s sent %d messages, want %d", environment, got, want)
		}
	}
}
