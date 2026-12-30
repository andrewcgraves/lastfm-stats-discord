package bot

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/digest"
	"github.com/bwmarrin/discordgo"
)

// The simulations run the bot at its production timings on synctest's fake
// clock, with faults drawn from a seed. A failure names its seed. Replay it with
// `go test ./internal/bot -run Simulation -seed N`.
var seedFlag = flag.Uint64("seed", 0, "run the simulations with this seed only")

func simulate(t *testing.T, seeds uint64, run func(t *testing.T, rng *rand.Rand)) {
	first, last := uint64(1), seeds
	if *seedFlag != 0 {
		first, last = *seedFlag, *seedFlag
	}
	for seed := first; seed <= last; seed++ {
		t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { run(t, rand.New(rand.NewPCG(seed, 0))) })
		})
	}
}

// Over two days of random outages, the watchdog must exit during any outage
// that lasts exitAfter, never exit in a shorter one, and try to reconnect
// throughout. An outage is either a dropped connection or one that stays open
// but stops sending heartbeat ACKs.
func TestSimulationWatchdog(t *testing.T) {
	const (
		interval       = 30 * time.Second
		reconnectAfter = 5 * time.Minute
		exitAfter      = 30 * time.Minute
		heartbeat      = 41 * time.Second
	)
	simulate(t, 200, func(t *testing.T, rng *rand.Rand) {
		h := newHarness(t)
		var (
			mu       sync.Mutex
			exited   time.Time
			attempts []time.Time // forced reconnects, seen as requests for the gateway URL
		)
		h.discord.respond = func(r recorded) (int, string) {
			if r.Path == "/gateway" {
				mu.Lock()
				attempts = append(attempts, time.Now())
				mu.Unlock()
			}
			return http.StatusServiceUnavailable, `{}`
		}
		h.bot.s.MaxRestRetries = 0

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go h.bot.Watchdog(ctx, interval, reconnectAfter, exitAfter, func(error) {
			mu.Lock()
			exited = time.Now()
			mu.Unlock()
		})
		// observed waits for the watchdog to go idle, then returns what it did
		// since the last call.
		observed := func() (exit time.Time, tries []time.Time) {
			synctest.Wait()
			mu.Lock()
			defer mu.Unlock()
			tries, attempts = attempts, nil
			return exited, tries
		}

		for end := time.Now().Add(48 * time.Hour); time.Now().Before(end); {
			for up := time.Duration(rng.Int64N(int64(3 * time.Hour))); up > 0; up -= heartbeat {
				h.setGateway(true, time.Now())
				time.Sleep(heartbeat)
			}
			if exit, _ := observed(); !exit.IsZero() {
				t.Fatalf("exited at %s while the connection was healthy", exit)
			}

			silent := rng.IntN(2) == 0
			length := time.Duration(rng.Int64N(int64(50 * time.Minute)))
			began := time.Now()
			if silent {
				began = began.Add(heartbeatStaleAfter - heartbeat) // when it starts to count as unhealthy
			} else {
				h.setGateway(false, time.Now())
			}
			time.Sleep(length)
			exit, tries := observed()

			down := time.Since(began)
			// The watchdog looks every interval, so it notices an outage and acts on it late by up to one each.
			switch {
			case down > exitAfter+2*interval && exit.IsZero():
				t.Fatalf("no exit after an outage of %s (silent=%v)", down, silent)
			case down < exitAfter && !exit.IsZero():
				t.Fatalf("exited after an outage of only %s (silent=%v)", down, silent)
			}
			until := time.Now()
			if !exit.IsZero() {
				until = exit
			}
			last := began
			for _, at := range append(tries, until) {
				if gap := at.Sub(last); gap > reconnectAfter+2*interval {
					t.Fatalf("no reconnect attempt for %s of an outage (silent=%v)", gap, silent)
				}
				last = at
			}
			if !exit.IsZero() {
				return
			}
		}
	})
}

// Whatever mix of failures the database and Discord produce, a scheduled digest
// either arrives whole and in order, or stops at a message Discord kept
// refusing, or is replaced by a notice when it could not be built.
func TestSimulationScheduledDigest(t *testing.T) {
	simulate(t, 300, func(t *testing.T, rng *rand.Rand) {
		h := newHarness(t)
		h.bot.s.MaxRestRetries = 0
		buildFails, sendFails := rng.Float64(), rng.Float64()*0.8

		pages := 1 + rng.IntN(4)
		builds, built := 0, false
		h.digest.fn = func(int) (*digest.Digest, error) {
			builds++
			if rng.Float64() < buildFails {
				return nil, errors.New("database down")
			}
			built = true
			d := &digest.Digest{}
			for i := range pages * 10 {
				d.Embeds = append(d.Embeds, &discordgo.MessageEmbed{Title: fmt.Sprintf("page %d", i/10)})
			}
			return d, nil
		}

		var delivered []string
		refusals, refused := 0, false // refusals counts failures in a row for the message being sent
		h.discord.respond = func(r recorded) (int, string) {
			if rng.Float64() < sendFails {
				refusals++
				refused = refusals == 5
				return []int{500, 502, 503}[rng.IntN(3)], `{}`
			}
			refusals = 0
			m := decode(t, r)
			if embeds, _ := m["embeds"].([]any); len(embeds) > 0 {
				delivered = append(delivered, embeds[0].(map[string]any)["title"].(string))
			} else {
				delivered = append(delivered, m["content"].(string))
			}
			return http.StatusOK, `{"id":"1"}`
		}

		start := time.Now()
		h.bot.RunScheduledDigest(t.Context())
		if took := time.Since(start); took > 20*time.Minute {
			t.Errorf("took %s, longer than its 20 minute budget", took)
		}

		if !built {
			if builds != 3 {
				t.Errorf("gave up after %d builds, want 3", builds)
			}
			if len(delivered) > 1 || (len(delivered) == 1 && !strings.Contains(delivered[0], "couldn't build")) {
				t.Errorf("a digest that was never built delivered %q", delivered)
			}
			return
		}
		for i, title := range delivered {
			if title != fmt.Sprintf("page %d", i) {
				t.Fatalf("message %d was %q: lost, repeated or out of order in %q", i, title, delivered)
			}
		}
		if len(delivered) != pages && !refused {
			t.Errorf("delivered %d of %d messages without Discord refusing one 5 times", len(delivered), pages)
		}
	})
}
