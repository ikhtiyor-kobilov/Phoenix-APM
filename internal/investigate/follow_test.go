package investigate

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/phoenix-io/phoenix/internal/model"
)

// An application's investigation has to read the failures of what it calls: the
// cause two calls down is recorded there, not on the application's services.
func TestInvestigate_FollowCallsReadsEverythingBelowTheNamedServices(t *testing.T) {
	window := model.TimeRange{From: time.Now().Add(-time.Hour), To: time.Now()}
	want := []string{"kafka", "order", "payment", "postgres", "redis"}

	for _, follow := range []bool{true, false} {
		store := &fakeStore{topology: checkoutTopology()}
		engine, err := New(Options{Telemetry: store, Signals: store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := engine.Investigate(context.Background(), Request{
			Range: window, Services: []string{"order"}, FollowCalls: follow,
			AllowedServices: []string{"order", "payment"},
		}); err != nil {
			t.Fatal(err)
		}
		got := slices.Clone(store.eventFilter.Services)
		slices.Sort(got)
		if !follow {
			if !slices.Equal(got, []string{"order"}) {
				t.Errorf("without FollowCalls the failures of %v were read", got)
			}
			continue
		}
		if !slices.Equal(got, want) {
			t.Errorf("read the failures of %v, want %v", got, want)
		}
		// Never wider than the caller may see.
		issues := slices.Clone(store.issueFilter.AllowedServices)
		slices.Sort(issues)
		if !slices.Equal(issues, []string{"order", "payment"}) {
			t.Errorf("read the issues of %v", issues)
		}
		if !slices.Equal(store.eventFilter.AllowedServices, []string{"order", "payment"}) {
			t.Errorf("the event scope became %v", store.eventFilter.AllowedServices)
		}
	}
}

func TestAffectedServices_TheFailingOneIsNeverCutOff(t *testing.T) {
	named := make([]string, 0, maxAnalysedServices+4)
	for i := range maxAnalysedServices + 4 {
		named = append(named, string(rune('a'+i)))
	}
	got := affectedServices([]model.SignalEvent{{Service: "zeta"}}, Request{Services: named}, origins{})
	if len(got) != maxAnalysedServices || got[0] != "zeta" {
		t.Errorf("analysed %v", got)
	}
}
