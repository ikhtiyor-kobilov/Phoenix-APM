package api

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/phoenix-io/phoenix/internal/auth"
	"github.com/phoenix-io/phoenix/internal/investigate"
)

const (
	// maxInvestigatedWindow is the most of a window one investigation reads.
	// The failure sample is bounded, so over a week it would hold the week's
	// first hour and say nothing about now.
	maxInvestigatedWindow = 6 * time.Hour
	// windowInvestigationsAtOnce bounds how many run side by side: each is a
	// few dozen reads, and an outage is when everybody asks at once.
	windowInvestigationsAtOnce = 2
)

// windowSlots is the server-wide allowance.
var windowSlots = make(chan struct{}, windowInvestigationsAtOnce)

// investigationSections are the sections one investigation quotes, beside its
// own: the map's calls, the slow transactions, the sampled trace ids, the error
// text, the statements, the log lines, the deploys. They are in its sentences as well as its fields, so an account
// denied one of them is refused rather than handed an answer with holes that
// may still say it.
var investigationSections = []auth.Section{
	auth.SectionMap, auth.SectionTransactions, auth.SectionTraces,
	auth.SectionErrors, auth.SectionPerformance, auth.SectionDatabases,
	auth.SectionLogs, auth.SectionInfrastructure, auth.SectionChanges, auth.SectionIncidents,
}

// handleWindowInvestigation answers "what is wrong here, and what is it all
// coming from" for a window, without an incident having been opened.
func (s *Server) handleWindowInvestigation(w http.ResponseWriter, r *http.Request) error {
	for _, section := range investigationSections {
		if !principal(r).CanSeeSection(section) {
			return &httpError{status: http.StatusForbidden, code: codeForbidden,
				message: "an investigation quotes the " + string(section) + " section, which this account has no access to"}
		}
	}
	q := r.URL.Query()
	window, err := parseTimeRange(q, s.now())
	if err != nil {
		return err
	}
	service := q.Get("service")
	if service != "" {
		if err := requireServiceInScope(r, service); err != nil {
			return err
		}
	}
	members, err := s.appServices(r)
	if err != nil {
		return err
	}
	if service != "" {
		members = nil
	}

	// Whole minutes: every rollup is, and it is what lets two people looking
	// at "the last hour" share one answer.
	window.To = window.To.Truncate(time.Minute)
	window.From = window.From.Truncate(time.Minute)
	if window.Duration() > maxInvestigatedWindow {
		window.From = window.To.Add(-maxInvestigatedWindow)
	}
	if !window.To.After(window.From) {
		window.From = window.To.Add(-time.Minute)
	}

	req := investigate.Request{
		Range:           window,
		Environment:     q.Get("env"),
		Service:         service,
		Services:        members,
		FollowCalls:     true,
		Source:          investigate.SourceManual,
		AllowedServices: principal(r).AllowedServices(),
	}
	// An application with no services has nothing to investigate, and an empty
	// list means the whole estate to the engine.
	if service == "" && members != nil && len(members) == 0 {
		writeJSON(w, http.StatusOK, investigate.Investigation{Range: window, Source: req.Source, ComputedAt: s.now()})
		return nil
	}

	result, err := s.windowInvestigations.get(r.Context(), windowKey(req),
		func(ctx context.Context) (investigate.Investigation, error) {
			select {
			case windowSlots <- struct{}{}:
				defer func() { <-windowSlots }()
			case <-ctx.Done():
				return investigate.Investigation{}, ctx.Err()
			}
			return s.investigator.Investigate(ctx, req)
		})
	if err != nil {
		return investigationError(err)
	}
	// A thousand events twice over, which no reader of this answer draws.
	result.Timeline = nil
	result.Graph.Events = nil
	writeJSON(w, http.StatusOK, result)
	return nil
}

// windowKey is everything the answer depends on. Unrestricted and "may see
// nothing" are different callers and must never share one.
func windowKey(req investigate.Request) string {
	list := func(names []string) string {
		if names == nil {
			return "*"
		}
		sorted := slices.Clone(names)
		slices.Sort(sorted)
		return strconv.Itoa(len(sorted)) + "\n" + strings.Join(sorted, "\n")
	}
	return strings.Join([]string{
		strconv.FormatInt(req.Range.From.Unix(), 10), strconv.FormatInt(req.Range.To.Unix(), 10),
		req.Environment, req.Service, list(req.Services), list(req.AllowedServices),
	}, "\x00")
}
