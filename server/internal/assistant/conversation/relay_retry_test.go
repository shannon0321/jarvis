package conversation

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

type attemptRecorder struct {
	events                      []string
	began                       time.Time
	reserveErr, sendErr         error
	reserved, ambiguous, landed bool
}

func (a *attemptRecorder) ReserveAttempt(at time.Time) (bool, error) {
	a.events = append(a.events, "reserve")
	a.began = at
	return a.reserved, a.reserveErr
}

func (a *attemptRecorder) SendAttempt(context.Context) (bool, error) {
	a.events = append(a.events, "send")
	return a.ambiguous, a.sendErr
}

func (a *attemptRecorder) LookForAttempt() bool {
	a.events = append(a.events, "look")
	return a.landed
}

func (a *attemptRecorder) RememberDoubt(context.Context) {
	a.events = append(a.events, "remember")
}

func TestRelayAttemptRequiresDurableReservationAndReconcilesBeforeRetry(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.January, 1, 12, 0, 0, 0, time.UTC)
	domain := New(Dependencies{Now: func() time.Time { return now }, Logf: t.Logf})
	failed := errors.New("unavailable")
	const retryGap = 30 * time.Second
	for _, tc := range []struct {
		name       string
		attempt    attemptRecorder
		triedAt    time.Time
		wantEvents []string
		wantRetry  time.Duration
		wantErr    error
	}{
		{"stale head", attemptRecorder{}, time.Time{}, []string{"reserve"}, retryGap, nil},
		{"store unavailable", attemptRecorder{reserveErr: failed}, time.Time{}, []string{"reserve"}, retryGap, failed},
		{"refused", attemptRecorder{reserved: true, sendErr: failed}, time.Time{}, []string{"reserve", "send"}, 0, failed},
		{"ambiguous but visible", attemptRecorder{reserved: true, ambiguous: true, sendErr: context.DeadlineExceeded, landed: true}, time.Time{}, []string{"reserve", "send", "look"}, 0, nil},
		{"ambiguous and missing", attemptRecorder{reserved: true, ambiguous: true, sendErr: context.DeadlineExceeded}, now.Add(-time.Minute), []string{"reserve", "send", "look", "remember"}, RelayLookGap, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			retry, err := domain.TryQueuedRelay(t.Context(), "main", tc.triedAt, retryGap, &tc.attempt)
			if retry != tc.wantRetry || !errors.Is(err, tc.wantErr) || !slices.Equal(tc.attempt.events, tc.wantEvents) {
				t.Fatalf("retry=%v err=%v events=%v; want %v %v %v", retry, err, tc.attempt.events, tc.wantRetry, tc.wantErr, tc.wantEvents)
			}
			wantBegan := tc.triedAt
			if wantBegan.IsZero() {
				wantBegan = now
			}
			if !tc.attempt.began.Equal(wantBegan) {
				t.Fatalf("reserved at %v, want %v", tc.attempt.began, wantBegan)
			}
		})
	}
}
