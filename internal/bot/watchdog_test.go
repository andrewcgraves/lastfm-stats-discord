package bot

import (
	"testing"
	"time"
)

func TestWatchdogState(t *testing.T) {
	t0 := time.Date(2026, 9, 15, 14, 15, 0, 0, time.UTC)
	at := func(d time.Duration) time.Time { return t0.Add(d) }

	type step struct {
		at      time.Duration
		healthy bool
		want    watchdogAction
	}
	tests := map[string]struct {
		reconnect, exit time.Duration
		steps           []step
	}{
		"healthy does nothing": {
			reconnect: 5 * time.Minute, exit: 30 * time.Minute,
			steps: []step{{0, true, actionNone}, {time.Hour, true, actionNone}},
		},
		"brief blip is left to discordgo": {
			reconnect: 5 * time.Minute, exit: 30 * time.Minute,
			steps: []step{{0, false, actionNone}, {2 * time.Minute, false, actionNone}, {3 * time.Minute, true, actionNone}},
		},
		"prolonged outage forces reconnects, spaced out, then exits": {
			reconnect: 5 * time.Minute, exit: 30 * time.Minute,
			steps: []step{
				{0, false, actionNone},
				{5 * time.Minute, false, actionReconnect},
				{6 * time.Minute, false, actionNone},
				{10 * time.Minute, false, actionReconnect},
				{29 * time.Minute, false, actionReconnect},
				{30 * time.Minute, false, actionExit},
			},
		},
		"recovery resets the clock": {
			reconnect: 5 * time.Minute, exit: 30 * time.Minute,
			steps: []step{
				{0, false, actionNone},
				{25 * time.Minute, false, actionReconnect},
				{26 * time.Minute, true, actionNone},
				{27 * time.Minute, false, actionNone},
				{50 * time.Minute, false, actionReconnect}, // 23m into the new outage: no exit yet
				{57 * time.Minute, false, actionExit},
			},
		},
		"exit disabled": {
			reconnect: 5 * time.Minute, exit: 0,
			steps: []step{{0, false, actionNone}, {48 * time.Hour, false, actionReconnect}},
		},
		"everything disabled": {
			steps: []step{{0, false, actionNone}, {48 * time.Hour, false, actionNone}},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			w := &watchdogState{reconnectAfter: tc.reconnect, exitAfter: tc.exit}
			for i, s := range tc.steps {
				if got := w.observe(at(s.at), s.healthy); got != s.want {
					t.Fatalf("step %d (t+%s healthy=%v): got %v, want %v", i, s.at, s.healthy, got, s.want)
				}
			}
		})
	}
}

// TestWatchdogStateExhaustively proves the watchdog's rules for every sequence
// of checks up to checks long, not only the ones above. Checks come one or two
// ticks apart, because a busy ticker drops ticks.
func TestWatchdogStateExhaustively(t *testing.T) {
	const (
		tick   = 30 * time.Second
		checks = 8
	)
	// outage is the specification's own memory, kept apart from watchdogState.
	type outage struct {
		down       bool
		since      time.Time
		reconnects []time.Time
	}
	for reconnect := time.Duration(0); reconnect <= 3*tick; reconnect += tick {
		for exit := time.Duration(0); exit <= 6*tick; exit += tick {
			var explore func(w watchdogState, o outage, now time.Time, history string)
			explore = func(w watchdogState, o outage, now time.Time, history string) {
				if len(history) == 2*checks {
					return
				}
				for gap := range 2 {
					for _, healthy := range []bool{true, false} {
						w, o, now := w, o, now.Add(time.Duration(gap+1)*tick)
						history := history + string("12"[gap]) + map[bool]string{true: "+", false: "-"}[healthy]
						got := w.observe(now, healthy)
						fail := func(rule string) {
							t.Fatalf("reconnect=%s exit=%s checks=%s: %s, got action %d", reconnect, exit, history, rule, got)
						}

						if healthy {
							if got != actionNone {
								fail("a healthy connection is left alone")
							}
							explore(w, outage{}, now, history)
							continue
						}
						if !o.down {
							o = outage{down: true, since: now}
						}
						down := now.Sub(o.since)
						lastTry := o.since
						if n := len(o.reconnects); n > 0 {
							lastTry = o.reconnects[n-1]
						}
						if mustExit := exit > 0 && down >= exit && down > 0; mustExit != (got == actionExit) {
							fail("exit exactly when the outage has lasted exitAfter")
						}
						if got == actionExit {
							continue
						}
						if mustTry := reconnect > 0 && now.Sub(lastTry) >= reconnect; mustTry != (got == actionReconnect) {
							fail("reconnect exactly when reconnectAfter has passed since the outage began or the last try")
						}
						if got == actionReconnect {
							o.reconnects = append(o.reconnects[:len(o.reconnects):len(o.reconnects)], now)
						}
						explore(w, o, now, history)
					}
				}
			}
			explore(watchdogState{reconnectAfter: reconnect, exitAfter: exit}, outage{}, time.Date(2026, 9, 15, 0, 0, 0, 0, time.UTC), "")
		}
	}
}
