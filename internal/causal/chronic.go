package causal

import (
	"time"

	"github.com/phoenix-io/phoenix/internal/model"
)

// Chronic failures. Every real system fails a little all the time — cards
// declined over a limit, a client that sends a bad id — and an investigation
// window with a lead-in reads those as failures like any other. The earliest
// of them then wins "first bad event" and the ranking follows it, so an
// incident that began at 08:24 is blamed on a decline that has happened every
// minute since breakfast.
//
// A failure is chronic when it was already happening well before the alert, at
// the rate it has happened since. The alert is not when the incident began: a
// rule needs minutes of failures before it fires, and by then a short outage is
// over. What happened in those minutes is the incident. A chronic failure stays
// on the timeline — it did happen — and leaves the reasoning about what started
// the incident.

const (
	// chronicMinBefore is how many times a fingerprint has to have occurred
	// before the incident to be called a habit rather than a coincidence.
	chronicMinBefore = 3

	// chronicMinHistory is how much of the window has to lie before the
	// incident. Seconds of history make any rate look like anything.
	chronicMinHistory = 2 * time.Minute

	// chronicRiseFactor is how much faster a fingerprint has to occur than it
	// used to be part of the incident. Twice, as with the detectors' latency
	// rules: less is within what a steady rate does minute to minute.
	chronicRiseFactor = 2.0

	// alertDelay is how long failures may have gone on before the alert about
	// them fired: the five minutes a rule measures over, and as much again for
	// how long it has to hold. Half the time before the alert when that is less.
	// shortcut: one delay for every rule, pass the rule's own when one holds longer.
	alertDelay = 10 * time.Minute
)

// ChronicFingerprints returns the fingerprints in events that were a habit when
// the alert fired. Events without a fingerprint are never chronic.
func ChronicFingerprints(events []model.SignalEvent, window model.TimeRange, alert time.Time) map[string]bool {
	seen := map[string][]time.Time{}
	for _, e := range events {
		if e.Fingerprint != "" {
			seen[e.Fingerprint] = append(seen[e.Fingerprint], e.Timestamp)
		}
	}
	out := map[string]bool{}
	for fp, at := range seen {
		if habitual(at, window, alert) {
			out[fp] = true
		}
	}
	return out
}

// habitual reports whether something that happened at these times was happening
// before the incident and did not change with it: neither in the minutes the
// alert needed to fire nor since.
func habitual(at []time.Time, window model.TimeRange, alert time.Time) bool {
	lead := alert.Sub(window.From)
	noticing := min(alertDelay, lead/2)
	history, after := lead-noticing, window.To.Sub(alert)
	if history < chronicMinHistory || after <= 0 {
		return false
	}
	var before, during, since int
	for _, t := range at {
		switch {
		case t.Before(window.From) || !t.Before(window.To):
		case t.Before(alert.Add(-noticing)):
			before++
		case t.Before(alert):
			during++
		default:
			since++
		}
	}
	usual := chronicRiseFactor * float64(before) / history.Seconds()
	return before >= chronicMinBefore &&
		float64(during)/noticing.Seconds() < usual && float64(since)/after.Seconds() < usual
}
