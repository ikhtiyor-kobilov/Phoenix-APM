package notify_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/phoenix-io/phoenix/internal/notify"
)

type oneTelegramChannel struct{}

func (oneTelegramChannel) Channels(context.Context) ([]notify.Channel, error) {
	return []notify.Channel{{
		ID: 1, Name: "on-call", Kind: notify.KindTelegram, Enabled: true,
		Config: map[string]any{"bot_token": "1:a"},
	}}, nil
}

// longPoll stands in for Telegram: a getUpdates stays open for thirty seconds,
// or until the caller hangs up.
type longPoll struct{ open atomic.Int32 }

func (l *longPoll) RoundTrip(r *http.Request) (*http.Response, error) {
	l.open.Add(1)
	defer l.open.Add(-1)
	select {
	case <-r.Context().Done():
		return nil, r.Context().Err()
	case <-time.After(30 * time.Second):
		return &http.Response{
			StatusCode: http.StatusOK, Header: http.Header{}, Request: r,
			Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":[]}`)),
		}, nil
	}
}

// Telegram gives a bot's updates to one reader and answers a second one with
// "409 Conflict: terminated by other getUpdates request", so two replicas that
// both ask keep cutting each other off.
func TestTelegramIsReadByTheLeadingReplicaOnly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		var firstLeads atomic.Bool
		firstLeads.Store(true)
		replica := func(leads func() bool) *longPoll {
			telegram := &longPoll{}
			sender := notify.NewTelegramSender(notify.TelegramOptions{Client: &http.Client{Transport: telegram}})
			go notify.NewTelegramSupervisor(oneTelegramChannel{}, sender, &tapped{}, nil, nil, leads).Run(ctx)
			return telegram
		}
		first := replica(firstLeads.Load)
		second := replica(func() bool { return !firstLeads.Load() })
		check := func(when string, wantFirst, wantSecond int32) {
			t.Helper()
			synctest.Wait()
			if a, b := first.open.Load(), second.open.Load(); a != wantFirst || b != wantSecond {
				t.Errorf("%s: open polls = %d and %d, want %d and %d", when, a, b, wantFirst, wantSecond)
			}
		}

		check("at the start", 1, 0)
		time.Sleep(45 * time.Second)
		check("while the first leads", 1, 0)

		firstLeads.Store(false)
		time.Sleep(20 * time.Second)
		check("after the second took over", 0, 1)

		cancel()
		check("after shutdown", 0, 0)
	})
}
