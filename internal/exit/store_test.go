package exit

import (
	"testing"
	"time"
)

func TestSubscriptionUpdateDue(t *testing.T) {
	at := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		every string
		err   string
		after time.Duration
		due   bool
	}{
		{"24h", "", 23 * time.Hour, false},
		{"24h", "", 24 * time.Hour, true},
		{"off", "", 30 * 24 * time.Hour, false},
		{"7d", "", 6 * 24 * time.Hour, false},
		// a failed download is retried within the hour
		{"7d", "the server answered 503", time.Hour, true},
		{"24h", "the server answered 503", 59 * time.Minute, false},
	} {
		sub := &MihomoSubscription{Every: c.every, Error: c.err, UpdatedAt: at}
		if got := sub.UpdateDue(at.Add(c.after)); got != c.due {
			t.Errorf("every %s, error %q, after %v: due = %v", c.every, c.err, c.after, got)
		}
	}
}

func TestSubscriptionNextUpdate(t *testing.T) {
	at := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		every, err string
		want       time.Time
	}{
		{"24h", "", at.Add(24 * time.Hour)},
		{"7d", "the server answered 503", at.Add(time.Hour)},
		{"off", "", time.Time{}},
	} {
		sub := &MihomoSubscription{Every: c.every, Error: c.err, UpdatedAt: at}
		if got := sub.NextUpdate(); !got.Equal(c.want) {
			t.Errorf("every %s, error %q: next %v, want %v", c.every, c.err, got, c.want)
		}
	}
}
