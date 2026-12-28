package api_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/phoenix-io/phoenix/internal/auth"
)

func TestWindowInvestigation_CoversTheWholeEstateAnApplicationOrAService(t *testing.T) {
	for _, tc := range []struct {
		query   string
		service string
		members []string
	}{
		{"", "", nil},
		{"?app=shop", "", []string{"cart", "checkout"}},
		{"?app=shop&service=checkout", "checkout", nil},
	} {
		h := newAuthServer(t, authTestConfig())
		token, csrf := h.seed(t, "viewer@example.com", auth.RoleViewer)
		seedApplications(t, h)

		rec := request(t, h.handler, http.MethodGet, "/api/v1/investigation"+tc.query, "", withSession(token, csrf))
		if rec.Code != http.StatusOK {
			t.Fatalf("%q: status = %d, body = %s", tc.query, rec.Code, rec.Body)
		}
		got := h.investigator.request()
		members := slices.Clone(got.Services)
		slices.Sort(members)
		if got.Service != tc.service || !slices.Equal(members, tc.members) || !got.FollowCalls {
			t.Errorf("%q: investigated %+v", tc.query, got)
		}
		if got.AllowedServices != nil {
			t.Errorf("%q: an unrestricted caller was restricted to %v", tc.query, got.AllowedServices)
		}
	}
}

func TestWindowInvestigation_KeepsToTheCallersServices(t *testing.T) {
	h := newAuthServer(t, authTestConfig())
	token, csrf := h.scopedSession(t, "scoped@example.com", "checkout")

	rec := request(t, h.handler, http.MethodGet, "/api/v1/investigation", "", withSession(token, csrf))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
	}
	if got := h.investigator.request().AllowedServices; !slices.Equal(got, []string{"checkout"}) {
		t.Fatalf("the engine was given scope %v", got)
	}
	rec = request(t, h.handler, http.MethodGet, "/api/v1/investigation?service=payments", "", withSession(token, csrf))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d for a service out of scope, want 404", rec.Code)
	}
}

func TestWindowInvestigation_ReadsAtMostSixHoursOnceAMinute(t *testing.T) {
	h := newAuthServer(t, authTestConfig())
	token, csrf := h.seed(t, "viewer@example.com", auth.RoleViewer)

	to := time.Now().UTC().Truncate(time.Minute)
	query := "?from=" + to.Add(-24*time.Hour).Format(time.RFC3339) + "&to=" + to.Format(time.RFC3339)
	for range 2 {
		rec := request(t, h.handler, http.MethodGet, "/api/v1/investigation"+query, "", withSession(token, csrf))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body)
		}
		var body struct {
			Timeline []json.RawMessage `json:"timeline"`
			Graph    struct {
				Events []json.RawMessage `json:"events"`
			} `json:"causal_graph"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(body.Timeline)+len(body.Graph.Events) != 0 {
			t.Error("the events were sent")
		}
	}
	got := h.investigator.request().Range
	if got.Duration() != 6*time.Hour || !got.To.Equal(to) {
		t.Errorf("investigated %v to %v", got.From, got.To)
	}
	if h.investigator.investigations() != 1 {
		t.Errorf("ran %d times for one question", h.investigator.investigations())
	}
}

// The answer quotes deploys, statements and log lines. It must not be the way
// around a section the account is denied.
func TestWindowInvestigation_IsRefusedToAnAccountDeniedWhatItQuotes(t *testing.T) {
	for _, section := range []string{"rca", "map", "transactions", "traces", "errors", "performance", "databases", "logs", "infrastructure", "changes", "incidents"} {
		h := newAuthServer(t, authTestConfig())
		token, csrf := h.seed(t, "viewer@example.com", auth.RoleViewer)
		admin, adminCSRF := h.seed(t, "admin@example.com", auth.RoleAdmin)
		viewer, err := h.dir.UserByEmail(t.Context(), "viewer@example.com")
		if err != nil {
			t.Fatal(err)
		}
		rec := request(t, h.handler, http.MethodPut, pathOfAccess(viewer.ID),
			`{"scope_mode":"all","applications":[],"denied_sections":["`+section+`"]}`, withSession(admin, adminCSRF))
		if rec.Code != http.StatusOK {
			t.Fatalf("set access = %d, %s", rec.Code, rec.Body)
		}
		rec = request(t, h.handler, http.MethodGet, "/api/v1/investigation", "", withSession(token, csrf))
		if rec.Code != http.StatusForbidden {
			t.Errorf("denied %s: status = %d, want 403", section, rec.Code)
		}
		if h.investigator.investigations() != 0 {
			t.Errorf("denied %s: the investigation ran anyway", section)
		}
	}
}
