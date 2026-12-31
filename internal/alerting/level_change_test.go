package alerting_test

import (
	"strings"
	"testing"
	"time"

	"github.com/phoenix-io/phoenix/internal/alerting"
	"github.com/phoenix-io/phoenix/internal/model"
	"github.com/phoenix-io/phoenix/internal/notify"
)

// A health rule's two levels are two series, so moving between them ends one.
// That is not a recovery, and "errors are back to normal" beside 62% errors
// was the last thing the reader saw.

func twoLevelRule() alerting.Rule {
	rule := healthRule(alerting.ScopeService)
	rule.Service = "checkout"
	rule.Definition.Critical = &alerting.Criteria{Match: alerting.MatchAny, Conditions: []alerting.Condition{
		{Metric: alerting.MetricErrorRate, Comparator: alerting.Above, Threshold: 0.3},
	}}
	rule.Definition.Warning = &alerting.Criteria{Match: alerting.MatchAny, Conditions: []alerting.Condition{
		{Metric: alerting.MetricErrorRate, Comparator: alerting.Above, Threshold: 0.05},
	}}
	return rule
}

// failing runs one tick, a minute after the last, with this share of failing calls.
func failing(t *testing.T, h *harness, percent uint64) {
	t.Helper()
	*h.clock = h.clock.Add(time.Minute)
	h.series.services = []model.ServiceSummary{{Name: "checkout", LastSeen: *h.clock, RED: red(100, percent, 0)}}
	tick(t, h)
}

func titles(messages []notify.Message) string {
	var all []string
	for _, m := range messages {
		all = append(all, m.Title)
	}
	return strings.Join(all, " | ")
}

func resolutions(messages []notify.Message) int {
	n := 0
	for _, m := range messages {
		if m.Resolved {
			n++
		}
	}
	return n
}

func TestLevelChange_IsNotAnnouncedAsARecovery(t *testing.T) {
	h := newHarness(t, []alerting.Rule{twoLevelRule()}, nil)
	failing(t, h, 10)
	failing(t, h, 60)
	failing(t, h, 10)
	if got := h.sender.all(); len(got) != 3 || resolutions(got) != 0 {
		t.Fatalf("messages = %s; want warning, critical, warning and no recovery", titles(got))
	}
	failing(t, h, 0)
	if got := h.sender.all(); len(got) != 4 || resolutions(got) != 1 {
		t.Errorf("messages = %s; want the one recovery at the end", titles(got))
	}
}

// With a `for`, the level being entered is pending for a while. The one being
// left stays until then: were it to end first, a problem that went away in
// between would never be reported as over.
func TestLevelChange_HoldsUntilTheNewLevelIsAnnounced(t *testing.T) {
	for name, levels := range map[string][2]uint64{"worse": {10, 60}, "better": {60, 10}} {
		t.Run(name, func(t *testing.T) {
			rule := twoLevelRule()
			rule.For = 3 * time.Minute
			h := newHarness(t, []alerting.Rule{rule}, nil)
			for range 4 {
				failing(t, h, levels[0])
			}
			failing(t, h, levels[1])
			if got := h.sender.all(); len(got) != 1 || resolutions(got) != 0 {
				t.Fatalf("messages = %s; want only the first level, still firing", titles(got))
			}
			failing(t, h, 0)
			if got := h.sender.all(); len(got) != 2 || resolutions(got) != 1 {
				t.Errorf("messages = %s; want the recovery told", titles(got))
			}
		})
	}
}

// A channel routed only the critical alerts hears nothing of the warning, so
// it still has to be told that the critical one ended — an on-call service
// keeps the page open until it is — in words that do not call it a recovery.
func TestLevelChange_IsToldToAChannelThatHearsOnlyOneLevel(t *testing.T) {
	ops, pager := &capturingSender{kind: "telegram"}, &capturingSender{kind: "webhook"}
	h := newHarness(t, []alerting.Rule{twoLevelRule()}, func(o *alerting.RunnerOptions) {
		o.Dispatch = notify.NewDispatcher(notify.DispatcherOptions{Senders: []notify.Sender{ops, pager}})
		o.Policies = &fakePolicies{policies: []alerting.Policy{{
			Name: "pages", Enabled: true, Severities: []alerting.Severity{alerting.SeverityCritical}, ChannelIDs: []int64{2},
		}}}
	})
	h.channels.channels = append(h.channels.channels, notify.Channel{ID: 2, Name: "pager", Kind: "webhook", Enabled: true})

	failing(t, h, 60)
	failing(t, h, 10)
	got := pager.all()
	if len(got) != 2 || !got[1].Resolved {
		t.Fatalf("pager heard %s; want the critical and its end", titles(got))
	}
	if want := "⚠️ checkout: the level is now Warning"; got[1].Title != want {
		t.Errorf("title = %q, want %q", got[1].Title, want)
	}
	if n := resolutions(ops.all()); n != 0 {
		t.Errorf("the rule's own channel heard %s; it was told of the warning instead", titles(ops.all()))
	}
}
