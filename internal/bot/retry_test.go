package bot

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"
)

func TestRetry(t *testing.T) {
	permanent, transient := errors.New("permanent"), errors.New("transient")
	minutes := func(n float64) time.Duration { return time.Duration(n * float64(time.Minute)) }

	for name, tc := range map[string]struct {
		results []error // what each call returns; the last repeats
		opts    []retryOption
		timeout time.Duration
		want    error
		calls   int
		// Waits are jittered by up to 20%, so the total lies in a range.
		minWait, maxWait time.Duration
	}{
		"first try":          {results: []error{nil}, calls: 1},
		"after failures":     {results: []error{transient, transient, nil}, calls: 3, minWait: minutes(0.8 * 3), maxWait: minutes(1.2 * 3)},
		"permanent error":    {results: []error{permanent}, want: permanent, calls: 1},
		"attempts exhausted": {results: []error{transient}, opts: []retryOption{maxAttempts(4)}, want: transient, calls: 4, minWait: minutes(0.8 * 7), maxWait: minutes(1.2 * 7)},
		"wait is capped":     {results: []error{transient}, opts: []retryOption{maxAttempts(6)}, want: transient, calls: 6, minWait: minutes(0.8 * 17), maxWait: minutes(1.2 * 17)}, // 1+2+4+5+5
		"cancelled":          {results: []error{transient}, timeout: minutes(0.5), want: context.DeadlineExceeded, calls: 1, minWait: minutes(0.5), maxWait: minutes(0.5)},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				if tc.timeout > 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, tc.timeout)
					defer cancel()
				}
				start, calls := time.Now(), 0
				err := retry(ctx, slog.New(slog.DiscardHandler), "x", func() (bool, error) {
					err := tc.results[min(calls, len(tc.results)-1)]
					calls++
					return !errors.Is(err, permanent), err
				}, append([]retryOption{backoffFrom(time.Minute, 5*time.Minute)}, tc.opts...)...)
				if !errors.Is(err, tc.want) || calls != tc.calls {
					t.Errorf("got %v after %d calls, want %v after %d", err, calls, tc.want, tc.calls)
				}
				if took := time.Since(start); took < tc.minWait || took > tc.maxWait {
					t.Errorf("waited %s, want %s to %s", took, tc.minWait, tc.maxWait)
				}
			})
		})
	}
}
