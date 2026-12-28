package investigate

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/phoenix-io/phoenix/internal/model"
)

func investigateAs(t *testing.T, store *fakeStore, allowed []string) Investigation {
	t.Helper()
	engine, err := New(Options{Telemetry: store, Signals: store, Changes: store})
	if err != nil {
		t.Fatal(err)
	}
	result, err := engine.Investigate(context.Background(), Request{Range: window(), AllowedServices: allowed})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// The change log reads an empty list as every service. With nothing failing
// the list is empty, and that must never answer a scoped caller with the
// deploys of teams they are not in.
func TestInvestigate_AScopedCallerReadsOnlyTheirOwnDeploys(t *testing.T) {
	for _, tc := range []struct {
		name    string
		allowed []string
		want    []string
		reads   int
	}{
		{"nothing failing", []string{"order"}, []string{"order"}, 1},
		{"no services at all", []string{}, nil, 0},
		{"unrestricted", nil, nil, 1},
	} {
		store := &fakeStore{topology: checkoutTopology()}
		investigateAs(t, store, tc.allowed)
		if len(store.changeFilters) != tc.reads {
			t.Errorf("%s: read the change log %d times, want %d", tc.name, len(store.changeFilters), tc.reads)
			continue
		}
		if tc.reads > 0 && !slices.Equal(store.changeFilters[0].Services, tc.want) {
			t.Errorf("%s: read the deploys of %v, want %v", tc.name, store.changeFilters[0].Services, tc.want)
		}
	}
}

// The map a scoped caller gets has the hidden service's edge taken out, and the
// failed call still names it. The answer must not.
func TestInvestigate_AHiddenServiceIsNotNamed(t *testing.T) {
	store := &fakeStore{
		// What the store returns for this scope: the database, not the service.
		topology: model.Topology{Edges: []model.TopologyEdge{{Client: "order", Server: "postgres"}}},
		events: []model.SignalEvent{
			event(at(2), model.EventDependencyFailure, "order", "secret-ledger", "t1"),
			event(at(3), model.EventDependencyFailure, "order", "secret-ledger", "t2"),
			event(at(4), model.EventDependencyFailure, "order", "postgres", "t3"),
		},
		issues: []model.Issue{{Fingerprint: "a", Service: "order", Dependency: "secret-ledger"}},
	}
	named := func(allowed []string, name string) bool {
		body, err := json.Marshal(investigateAs(t, store, allowed))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(string(body), name)
	}
	if named([]string{"order"}, "secret-ledger") {
		t.Error("the answer names a service the caller may not see")
	}
	if !named([]string{"order"}, "postgres") {
		t.Error("the database their own service calls was hidden too")
	}
	if !named(nil, "secret-ledger") {
		t.Error("an unrestricted caller lost the dependency")
	}
}
