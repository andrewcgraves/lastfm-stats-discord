package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// journey is one thing a member or an operator relies on.
type journey struct {
	name string
	run  func(*stack, context.Context, *proof) error
}

// Each list has a stack of its own, and the stacks run side by side: an outage
// in one must not disturb a digest in another, and both digests spend most of
// their time waiting for a service that fails. Within a stack the journeys run
// in order.
var (
	imageJourneys  = []journey{{"config", (*stack).configJourney}}
	memberJourneys = []journey{
		{"commands", (*stack).commandsJourney},
		{"link", (*stack).linkJourney},
		{"manual-digest", (*stack).manualDigestJourney},
		{"contract", (*stack).contractJourney},
	}
	scheduleJourneys = []journey{
		{"scheduled-digest", (*stack).scheduledDigestJourney},
		{"contract", (*stack).contractJourney},
	}
	channelJourneys = []journey{
		{"channels", (*stack).channelsJourney},
		{"contract", (*stack).contractJourney},
	}
	outageJourneys = []journey{
		{"gateway-outage", (*stack).gatewayOutageJourney},
		{"database-outage", (*stack).databaseOutageJourney},
		{"shutdown", (*stack).shutdownJourney},
		{"contract", (*stack).contractJourney},
	}
)

// scoreboard prints one line for each finished journey.
type scoreboard struct {
	mu     sync.Mutex
	out    io.Writer
	failed int
}

func (b *scoreboard) report(s *stack, name string, took time.Duration, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	path := s.rel(s.path(name + ".txt"))
	if err == nil {
		say(b.out, "ok    %-17s %5.1fs  %s", name, took.Seconds(), path)
		return
	}
	b.failed++
	say(b.out, "FAIL  %-17s %5.1fs  %s", name, took.Seconds(), path)
	for line := range strings.Lines(err.Error()) {
		say(b.out, "      %s", strings.TrimRight(line, "\n"))
	}
}

// run runs journeys one after the other. A failure does not stop the next one.
// Ctrl-C does, and says nothing about the journeys it cut short.
func (b *scoreboard) run(ctx context.Context, s *stack, journeys []journey) {
	for _, j := range journeys {
		start := time.Now()
		p, err := s.newProof(j.name, io.Discard)
		if err == nil {
			if err = j.run(s, ctx, p); err != nil {
				p.logf("FAILED: %v", err)
			}
			err = errors.Join(err, p.Close())
		}
		if ctx.Err() != nil {
			return
		}
		b.report(s, j.name, time.Since(start), err)
	}
}

func runAll(ctx context.Context, out io.Writer, s *stack, image string) (err error) {
	name := filepath.Base(s.dir)
	schedule, err := newStack(ctx, name+"-schedule")
	if err != nil {
		return err
	}
	outages, err := newStack(ctx, name+"-outages")
	if err != nil {
		return err
	}
	channels, err := newStack(ctx, name+"-channels")
	if err != nil {
		return err
	}
	for _, each := range []*stack{s, schedule, outages, channels} {
		if up, err := each.exists(ctx); err != nil {
			return err
		} else if up {
			return fmt.Errorf("run %s is already up. Remove it with cleanup, or pick another name with -run", each.rel(each.dir))
		}
	}

	start := time.Now()
	defer func() {
		// Clean up after Ctrl-C too, when ctx is already cancelled.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		err = errors.Join(err, cleanUp(ctx, out, s, schedule, outages, channels))
		say(out, "\n%.0fs in total", time.Since(start).Seconds())
	}()

	if err := s.prepare(ctx, image, nil); err != nil {
		return err
	}
	for _, each := range []*stack{schedule, outages, channels} {
		if err := each.prepare(ctx, "", s); err != nil {
			return err
		}
	}
	say(out, "      %-17s %5.1fs", "images", time.Since(start).Seconds())

	board := &scoreboard{out: out}
	launched := func(s *stack, journeys []journey) func() error {
		return func() error {
			start := time.Now()
			err := s.launchForJourneys(ctx)
			board.report(s, "launch", time.Since(start), err)
			if err == nil {
				board.run(ctx, s, journeys)
			}
			return nil // the scoreboard has it
		}
	}
	_ = together( // the scoreboard has every error
		func() error { board.run(ctx, s, imageJourneys); return nil },
		launched(s, memberJourneys),
		launched(schedule, scheduleJourneys),
		launched(outages, outageJourneys),
		launched(channels, channelJourneys),
	)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if board.failed > 0 {
		return fmt.Errorf("%d failed. If you meant to change what members see, update what the journey expects in cmd/verify/journeys.go", board.failed)
	}
	return nil
}

func (s *stack) launchForJourneys(ctx context.Context) error {
	p, err := s.newProof("launch", io.Discard)
	if err != nil {
		return err
	}
	err = s.up(ctx)
	if err == nil {
		err = s.doctor(ctx, p)
	}
	if err != nil {
		p.logf("FAILED: %v", err)
	}
	return errors.Join(err, p.Close())
}

// cleanUp removes the stacks. The images go last, because every stack uses the
// first one's.
func cleanUp(ctx context.Context, out io.Writer, stacks ...*stack) error {
	var downs, forgets []func() error
	for _, s := range stacks {
		downs = append(downs, func() error {
			if up, err := s.exists(ctx); err == nil && up {
				if err := s.collect(ctx); err != nil { // half a stack must still be removable
					say(out, "some evidence could not be saved: %v", err)
				}
			}
			return s.down(ctx)
		})
		forgets = append(forgets, func() error { return s.forget(ctx) })
	}
	return errors.Join(together(downs...), together(forgets...))
}
