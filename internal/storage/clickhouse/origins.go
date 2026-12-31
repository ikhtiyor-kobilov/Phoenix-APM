package clickhouse

import (
	"context"
	"fmt"
	"time"

	"github.com/phoenix-io/phoenix/internal/model"
)

// What an investigation reads to find where failed requests broke. The search
// itself is causal.FollowFailures; this is only the reading.

const (
	// failedRequestSample is how many failed requests are followed. What comes
	// out is a share, and two thousand settle a share to within two points
	// whatever the traffic is.
	failedRequestSample = 2000
	// failedRequestSpans bounds the rows they bring back.
	failedRequestSpans = 200_000
	// slowTimes and slowByNS are what makes a request slow: this many times the
	// median of its kind, and this much longer. The second keeps a request that
	// normally takes two milliseconds out of it when it takes seven.
	slowTimes = 3
	slowByNS  = 100_000_000
	// namesSample is how many calls to each name are matched with the service
	// that answered them.
	namesSample = 50
)

func buildFailedRequestsQuery(db string, f model.SignalFilter) (string, []any) {
	failing := signalPredicates(f)
	failing.add("status_code = 'error'")
	// A request failed when whoever took it says so. A failed call on its own
	// may have been retried, or done without.
	failing.add("(span_kind IN ('server', 'consumer') OR parent_span_id = toFixedString('', 8))")
	// A refusal is an answer, and a busy site gives them all day: they would
	// take the places in the sample. The same statuses as causal's.
	failing.add("NOT (http_status_code BETWEEN 400 AND 499 AND http_status_code NOT IN (408, 429))")

	return wholeRequestsQuery(db, f,
		fmt.Sprintf("SELECT trace_id FROM %s.spans%s GROUP BY trace_id", db, failing.where()), failing.args)
}

// wholeRequestsQuery reads every span of the requests another query picks.
func wholeRequestsQuery(db string, f model.SignalFilter, picked string, pickedArgs []any) (string, []any) {
	// Not narrowed to the failing services: the answer is usually below them.
	whole := &predicates{}
	whole.add("timestamp >= ? AND timestamp < ?", f.Range.From, f.Range.To)
	whole.addIf(f.Environment != "", "deployment_env = ?", f.Environment)
	whole.addScope("service_name", f.AllowedServices)

	// By hash rather than by time: the first two thousand of a storm are one
	// moment of it, and the two thousand smallest hashes are all of it.
	sql := fmt.Sprintf(`SELECT
	lower(hex(trace_id))                                                              AS trace,
	lower(hex(span_id)),
	if(parent_span_id = toFixedString('', 8), '', lower(hex(parent_span_id))),
	service_name,
	%s,
	toString(span_kind),
	status_code = 'error',
	timestamp,
	duration_ns,
	http_status_code,
	%s
FROM %s.spans%s AND trace_id IN (
	%s ORDER BY cityHash64(trace_id) LIMIT %d
)
ORDER BY trace, timestamp
LIMIT %d`, componentExpr, exceptionAttr("exception.type"),
		db, whole.where(), picked, failedRequestSample, failedRequestSpans)

	return sql, append(append([]any{}, whole.args...), pickedArgs...)
}

// requestsAndMedians is the requests that came in from outside, each beside
// the median of its kind. The median is over the baseline as well as the
// window: an outage shorter than half of that does not move it.
func requestsAndMedians(db string, f model.SignalFilter, baseline model.TimeRange) (string, []any) {
	usual := &predicates{}
	usual.add("ts >= ? AND ts < ?", baseline.From, baseline.To)
	usual.addIf(f.Environment != "", "deployment_env = ?", f.Environment)
	usual.addScope("service_name", f.AllowedServices)

	entry := signalPredicates(f)
	entry.add("span_kind IN ('server', 'consumer') AND parent_span_id = toFixedString('', 8)")

	return fmt.Sprintf(`(
	SELECT trace_id, toStartOfMinute(timestamp) AS minute,
		status_code != 'error' AND duration_ns >= %d * median AND duration_ns >= median + %d AS slow
	FROM (SELECT trace_id, timestamp, status_code, duration_ns, service_name, span_name FROM %s.spans%s) AS entry
	INNER JOIN (
		SELECT service_name, span_name, quantilesTDigestMerge(0.5, 0.9, 0.95, 0.99)(duration_quantiles)[1] AS median
		FROM %s.service_ops_1m%s GROUP BY service_name, span_name
	) AS usual USING (service_name, span_name)
)`, slowTimes, slowByNS, db, entry.where(), db, usual.where()), append(append([]any{}, entry.args...), usual.args...)
}

// SlowMinutes counts, minute by minute, the requests that came in and those
// that took far longer than their kind does.
func (q *Queries) SlowMinutes(ctx context.Context, f model.SignalFilter, baseline model.TimeRange) ([]model.MinuteOfRequests, error) {
	from, args := requestsAndMedians(q.db(), f, baseline)
	rows, err := q.client.Conn.Query(ctx, "SELECT minute, count(), countIf(slow) FROM "+from+" GROUP BY minute ORDER BY minute", args...)
	if err != nil {
		return nil, fmt.Errorf("query slow minutes: %w", err)
	}
	defer rows.Close()
	var out []model.MinuteOfRequests
	for rows.Next() {
		var m model.MinuteOfRequests
		if err := rows.Scan(&m.Minute, &m.Requests, &m.Slow); err != nil {
			return nil, fmt.Errorf("scan slow minute: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// SlowRequests reads a sample of the window's slow requests whole.
func (q *Queries) SlowRequests(ctx context.Context, f model.SignalFilter, baseline model.TimeRange) ([]model.RequestSpan, error) {
	from, args := requestsAndMedians(q.db(), f, baseline)
	sql, all := wholeRequestsQuery(q.db(), f, "SELECT trace_id FROM "+from+" WHERE slow", args)
	return q.requestSpans(ctx, sql, all)
}

// FailedRequests reads a sample of the window's failed requests whole, spans
// of one request together.
func (q *Queries) FailedRequests(ctx context.Context, f model.SignalFilter) ([]model.RequestSpan, error) {
	sql, args := buildFailedRequestsQuery(q.db(), f)
	return q.requestSpans(ctx, sql, args)
}

func (q *Queries) requestSpans(ctx context.Context, sql string, args []any) ([]model.RequestSpan, error) {
	rows, err := q.client.Conn.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("query whole requests: %w", err)
	}
	defer rows.Close()

	var out []model.RequestSpan
	for rows.Next() {
		var (
			span     model.RequestSpan
			kind     string
			duration uint64
		)
		if err := rows.Scan(&span.TraceID, &span.SpanID, &span.ParentSpanID, &span.Service, &span.Component, &kind,
			&span.Failed, &span.Start, &duration, &span.HTTPStatus, &span.Exception); err != nil {
			return nil, fmt.Errorf("scan whole request: %w", err)
		}
		span.Duration = time.Duration(duration)
		span.Inbound = kind == model.KindServer.String() || kind == model.KindConsumer.String()
		span.Outbound = kind == model.KindClient.String() || kind == model.KindProducer.String()
		out = append(out, span)
	}
	return out, rows.Err()
}

func buildAnsweredByQuery(db string, f model.SignalFilter, names []string) (string, []any) {
	calls := &predicates{}
	calls.add("timestamp >= ? AND timestamp < ?", f.Range.From, f.Range.To)
	calls.addIf(f.Environment != "", "deployment_env = ?", f.Environment)
	calls.addScope("service_name", f.AllowedServices)
	calls.add("span_kind IN ('client', 'producer') AND status_code != 'error'")
	calls.addIn(componentExpr, names)

	answers := &predicates{}
	answers.add("timestamp >= ? AND timestamp < ?", f.Range.From, f.Range.To)
	answers.addIf(f.Environment != "", "deployment_env = ?", f.Environment)
	answers.addScope("service_name", f.AllowedServices)
	answers.add("span_kind IN ('server', 'consumer')")

	sql := fmt.Sprintf(`WITH calls AS (
	SELECT trace_id, span_id, toString(%s) AS name FROM %s.spans%s
	ORDER BY timestamp DESC LIMIT %d BY name
)
SELECT name, argMax(service, answered) FROM (
	SELECT c.name AS name, toString(s.service_name) AS service, count() AS answered
	FROM (SELECT trace_id, parent_span_id, service_name FROM %s.spans%s AND trace_id IN (SELECT trace_id FROM calls)) AS s
	INNER JOIN calls AS c ON s.trace_id = c.trace_id AND s.parent_span_id = c.span_id
	GROUP BY name, service
)
GROUP BY name`, componentExpr, db, calls.where(), namesSample, db, answers.where())

	// The names are read twice, and so are their arguments.
	args := append([]any{}, calls.args...)
	return sql, append(args, answers.args...)
}

// AnsweredBy finds which service answers to each of the names it is called
// by, from the calls in the window that did get an answer. A name nothing
// answered is left out.
func (q *Queries) AnsweredBy(ctx context.Context, f model.SignalFilter, names []string) (map[string]string, error) {
	out := map[string]string{}
	if len(names) == 0 {
		return out, nil
	}
	sql, args := buildAnsweredByQuery(q.db(), f, names)
	rows, err := q.client.Conn.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("query service names: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var name, service string
		if err := rows.Scan(&name, &service); err != nil {
			return nil, fmt.Errorf("scan service name: %w", err)
		}
		out[name] = service
	}
	return out, rows.Err()
}

func buildCallOutcomesQuery(db string, f model.SignalFilter, components []string) (string, []any) {
	p := &predicates{}
	p.add("timestamp >= ? AND timestamp < ?", f.Range.From, f.Range.To)
	p.addIf(f.Environment != "", "deployment_env = ?", f.Environment)
	p.addScope("service_name", f.AllowedServices)
	p.add("span_kind IN ('client', 'producer')")
	p.addIn(componentExpr, components)
	return fmt.Sprintf(`SELECT
	service_name,
	toString(%s) AS component,
	toStartOfMinute(timestamp) AS minute,
	count(),
	countIf(status_code = 'error')
FROM %s.spans%s
GROUP BY service_name, component, minute`, componentExpr, db, p.where()), p.args
}

// CallOutcomes counts, by caller and minute, how the calls to some components
// went: whether a dependency failed everybody or only one of them.
func (q *Queries) CallOutcomes(ctx context.Context, f model.SignalFilter, components []string) ([]model.CallOutcome, error) {
	if len(components) == 0 {
		return nil, nil
	}
	sql, args := buildCallOutcomesQuery(q.db(), f, components)
	rows, err := q.client.Conn.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("query call outcomes: %w", err)
	}
	defer rows.Close()
	var out []model.CallOutcome
	for rows.Next() {
		var o model.CallOutcome
		if err := rows.Scan(&o.Caller, &o.Component, &o.Minute, &o.Calls, &o.Errors); err != nil {
			return nil, fmt.Errorf("scan call outcome: %w", err)
		}
		out = append(out, o)
	}
	return out, rows.Err()
}
