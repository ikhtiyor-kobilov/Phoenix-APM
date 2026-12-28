package api_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/phoenix-io/phoenix/internal/auth"
	"github.com/phoenix-io/phoenix/internal/model"
)

func seedApplications(t *testing.T, h *authHarness) {
	t.Helper()
	for service, app := range map[string]string{"checkout": "shop", "cart": "shop", "ledger": "billing", "batch": ""} {
		application := app
		if _, err := h.registry.UpdateRegistryEntry(t.Context(), service, "", model.RegistryPatch{Application: &application}); err != nil {
			t.Fatalf("seed registry: %v", err)
		}
	}
	h.testStore.services = []model.ServiceSummary{
		{Name: "checkout", RED: model.RED{Calls: 900, Errors: 9, CallsPerSec: 0.25}},
		{Name: "cart", RED: model.RED{Calls: 100, Errors: 1, CallsPerSec: 0.03}},
		{Name: "ledger", RED: model.RED{Calls: 50}},
	}
	h.testStore.transactions = []model.BusinessTransaction{
		{Service: "checkout", Name: "POST /checkout", RED: model.RED{Calls: 900},
			Status: &model.TransactionStatus{Level: model.TransactionCritical}},
		{Service: "ledger", Name: "POST /post", RED: model.RED{Calls: 50},
			Status: &model.TransactionStatus{Level: model.TransactionNormal}},
	}
	h.testStore.topology = model.Topology{
		Nodes: []model.TopologyNode{{Name: "checkout"}, {Name: "cart"}, {Name: "ledger"}, {Name: "postgres", Kind: model.NodeInfrastructure}},
		Edges: []model.TopologyEdge{
			{Client: "checkout", Server: "cart"},
			{Client: "cart", Server: "postgres"},
			{Client: "ledger", Server: "postgres"},
		},
	}
}

func TestApplications_GroupsByApplicationAndJudgesByTheWorstTransaction(t *testing.T) {
	h := newAuthServer(t, authTestConfig())
	token, csrf := h.seed(t, "viewer@example.com", auth.RoleViewer)
	seedApplications(t, h)

	rec := request(t, h.handler, http.MethodGet, "/api/v1/applications", "", withSession(token, csrf))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
	}
	var body struct {
		Applications []model.Application `json:"applications"`
		Unassigned   []string            `json:"unassigned"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Applications) != 2 || body.Applications[0].Name != "shop" {
		t.Fatalf("applications = %+v, want shop first", body.Applications)
	}
	shop := body.Applications[0]
	if shop.Calls != 1000 || shop.Errors != 10 || len(shop.Services) != 2 {
		t.Errorf("shop = %+v", shop)
	}
	if shop.Status.Level != model.TransactionCritical || shop.Transactions.Critical != 1 {
		t.Errorf("shop status = %+v, counts = %+v", shop.Status, shop.Transactions)
	}
	if len(body.Unassigned) != 1 || body.Unassigned[0] != "batch" {
		t.Errorf("unassigned = %v", body.Unassigned)
	}
}

func TestApplication_CarriesItsTiersTransactionsAndPartOfTheMap(t *testing.T) {
	h := newAuthServer(t, authTestConfig())
	token, csrf := h.seed(t, "viewer@example.com", auth.RoleViewer)
	seedApplications(t, h)

	rec := request(t, h.handler, http.MethodGet, "/api/v1/applications/shop", "", withSession(token, csrf))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
	}
	var detail model.ApplicationDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(detail.Tiers) != 2 || len(detail.BusinessTransactions) != 1 {
		t.Errorf("tiers = %d, transactions = %d", len(detail.Tiers), len(detail.BusinessTransactions))
	}
	// ledger to postgres is billing's edge, not the shop's.
	if len(detail.Edges) != 2 {
		t.Errorf("edges = %+v, want the shop's two", detail.Edges)
	}

	missing := request(t, h.handler, http.MethodGet, "/api/v1/applications/nothing", "", withSession(token, csrf))
	if missing.Code != http.StatusNotFound {
		t.Errorf("an unknown application = %d, want 404", missing.Code)
	}
}

// The list asks for every service's own transactions; one application's page
// asks for that application's, or a busier neighbour would use up its limit.
func TestApplications_ABusyNeighbourDoesNotHideTheirTransactions(t *testing.T) {
	h := newAuthServer(t, authTestConfig())
	token, csrf := h.seed(t, "viewer@example.com", auth.RoleViewer)
	seedApplications(t, h)

	request(t, h.handler, http.MethodGet, "/api/v1/applications", "", withSession(token, csrf))
	if filter := h.testStore.transactionFilter; !filter.EachService || filter.Services != nil {
		t.Errorf("the list reads %+v, want each service's own transactions", filter)
	}
	request(t, h.handler, http.MethodGet, "/api/v1/applications/shop", "", withSession(token, csrf))
	if filter := h.testStore.transactionFilter; filter.EachService || !slices.Equal(filter.Services, []string{"cart", "checkout"}) {
		t.Errorf("the shop's page reads %+v, want only the shop's transactions", filter)
	}
}

func TestApplications_NameOnlyServicesInScope(t *testing.T) {
	h := newAuthServer(t, authTestConfig())
	seedApplications(t, h)
	token, csrf := h.scopedSession(t, "guest@example.com", "checkout")

	rec := request(t, h.handler, http.MethodGet, "/api/v1/applications", "", withSession(token, csrf))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
	}
	body := rec.Body.String()
	if strings.Contains(body, "cart") || strings.Contains(body, "ledger") || strings.Contains(body, "billing") {
		t.Errorf("an application names services out of scope: %s", body)
	}
}

func TestRegistry_RefusesAnApplicationNameWithASlash(t *testing.T) {
	h := newAuthServer(t, authTestConfig())
	token, csrf := h.seed(t, "editor@example.com", auth.RoleEditor)
	rec := request(t, h.handler, http.MethodPut, "/api/v1/registry/checkout", `{"application":"shop/eu"}`, withSession(token, csrf))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

// A stopped service is named as quiet once it has been silent for as long as
// the admin allowed, and stays a member: its traces are still wanted.
func TestApplications_NameTheServicesThatWentQuiet(t *testing.T) {
	h := newAuthServer(t, authTestConfig())
	token, csrf := h.seed(t, "admin@example.com", auth.RoleAdmin)
	seedApplications(t, h)
	h.registry.mu.Lock()
	key := registryKey("cart", "")
	entry := h.registry.entries[key]
	entry.LastSeenAt = time.Now().Add(-45 * time.Minute)
	h.registry.entries[key] = entry
	h.registry.mu.Unlock()

	quiet := func(query string) []string {
		t.Helper()
		rec := request(t, h.handler, http.MethodGet, "/api/v1/applications"+query, "", withSession(token, csrf))
		var body struct {
			Applications []model.Application `json:"applications"`
			Quiet        []string            `json:"quiet"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("status = %d, err = %v, body = %s", rec.Code, err, rec.Body)
		}
		if len(body.Applications) != 2 || len(body.Applications[0].Services) != 2 {
			t.Errorf("applications = %+v; a quiet service must stay a member", body.Applications)
		}
		return body.Quiet
	}

	if got := quiet(""); !slices.Equal(got, []string{"cart"}) {
		t.Errorf("quiet = %v, want cart after the default half hour", got)
	}
	// An hour ago it was running, and a look at that hour lists it.
	at := func(ago time.Duration) string { return time.Now().Add(-ago).UTC().Format(time.RFC3339) }
	if got := quiet("?from=" + at(2*time.Hour) + "&to=" + at(time.Hour)); len(got) != 0 {
		t.Errorf("quiet an hour ago = %v, want none", got)
	}

	put := func(body string) {
		t.Helper()
		if rec := request(t, h.handler, http.MethodPut, "/api/v1/admin/settings", body, withSession(token, csrf)); rec.Code != http.StatusOK {
			t.Fatalf("put = %d, body = %s", rec.Code, rec.Body)
		}
	}
	put(`{"instance_name":"X","quiet_after_minutes":60,"retention":{"raw_days":7,"rollup_days":30}}`)
	if got := quiet(""); len(got) != 0 {
		t.Errorf("quiet = %v, want none once an hour is allowed", got)
	}
	// A console older than the setting sends none, and must not reset it.
	put(`{"instance_name":"X","retention":{"raw_days":7,"rollup_days":30}}`)
	if got := quiet(""); len(got) != 0 {
		t.Errorf("quiet = %v; a save without the field must keep it", got)
	}
}
