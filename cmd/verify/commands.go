package main

import (
	"cmp"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/fakeworld"
)

func (s *stack) launchCommand(ctx context.Context, out io.Writer, image string) error {
	if err := s.down(ctx); err != nil {
		return err
	}
	say(out, "building and starting %s", s.project)
	if err := s.prepare(ctx, image, nil); err != nil {
		return err
	}
	if err := s.up(ctx); err != nil {
		return err
	}
	return s.doctorCommand(ctx, out)
}

func (s *stack) cleanupCommand(ctx context.Context, out io.Writer) error {
	up, err := s.exists(ctx)
	if err != nil {
		return err
	}
	if up {
		if err := s.collect(ctx); err != nil { // half a stack must still be removable
			say(out, "some evidence could not be saved: %v", err)
		}
	}
	if err := errors.Join(s.down(ctx), s.forget(ctx)); err != nil {
		return err
	}
	say(out, "removed everything of %s. The evidence is in %s", s.project, s.rel(s.dir))
	return nil
}

func (s *stack) slashCommand(ctx context.Context, out io.Writer, user, command string, args []string) error {
	options := map[string]string{}
	for _, a := range args {
		name, value, ok := strings.Cut(a, "=")
		if !ok {
			return fmt.Errorf("%w: %q is not option=value", errUsage, a)
		}
		options[name] = value
	}
	return s.command("slash-"+strings.ReplaceAll(filepath.Base(command), " ", "-"), out, func(p *proof) error {
		it, err := s.slash(ctx, p, user, command, options)
		if err != nil {
			return err
		}
		return s.saveAttachments(ctx, p, it.Messages)
	})
}

// seen is a finished slash command, as the member saw it.
type seen struct {
	fakeworld.Interaction
	Messages []fakeworld.Message
}

func (it seen) text() string {
	var parts []string
	for _, m := range it.Messages {
		parts = append(parts, m.Content)
	}
	return strings.Join(parts, "\n")
}

// slash uses a command as user and waits until the bot has said all it will.
func (s *stack) slash(ctx context.Context, p *proof, user, command string, options map[string]string) (seen, error) {
	w, err := s.client(ctx)
	if err != nil {
		return seen{}, err
	}
	typed := "/" + command
	for name, value := range options {
		typed += " " + name + ":" + value
	}
	start := time.Now()
	id, err := w.Slash(ctx, user, command, options)
	if err != nil {
		return seen{}, fmt.Errorf("member %s typed %s: %w", user, typed, err)
	}
	// Nothing marks the last message of a reply, so wait for a quiet moment.
	const quiet = 500 * time.Millisecond
	var it seen
	last, since := "", time.Now()
	err = s.poll(ctx, 2*time.Minute, func() (bool, error) {
		got, err := w.Interaction(ctx, id)
		if err != nil {
			return false, err
		}
		it = seen{Interaction: got}
		thinking := len(got.Messages) == 0
		for _, m := range got.Messages {
			it.Messages = append(it.Messages, *m)
			thinking = thinking || m.Thinking
		}
		if now := show(it.Messages); now != last {
			last, since = now, time.Now()
		}
		return got.Expired || (!thinking && time.Since(since) > quiet), nil
	})
	took := since.Sub(start).Round(10 * time.Millisecond) // when the last message appeared
	if it.Expired {
		p.logf("member %s typed %s and saw: The application did not respond", user, typed)
		return it, fmt.Errorf("the bot did not acknowledge /%s within 3 seconds", command)
	}
	p.logf("member %s typed %s and saw, after %s:\n%s", user, typed, took, last)
	if err != nil {
		return it, fmt.Errorf("waiting for the reply to /%s: %w", command, err)
	}
	return it, nil
}

func (s *stack) saveAttachments(ctx context.Context, p *proof, msgs []fakeworld.Message) error {
	w, err := s.client(ctx)
	if err != nil {
		return err
	}
	for _, m := range msgs {
		for _, a := range m.Attachments {
			data, err := w.Attachment(ctx, a.ID)
			if err != nil {
				return err
			}
			if err := os.MkdirAll(s.path("attachments"), 0o755); err != nil {
				return err
			}
			path := s.path(filepath.Join("attachments", m.ID+"-"+filepath.Base(a.Filename)))
			if err := os.WriteFile(path, data, 0o644); err != nil {
				return err
			}
			p.logf("saved %s", s.rel(path))
		}
	}
	return nil
}

func (s *stack) digestCommand(ctx context.Context, out io.Writer) error {
	return s.command("digest", out, func(p *proof) error {
		msgs, err := s.digest(ctx, p)
		if err != nil {
			return err
		}
		return s.saveAttachments(ctx, p, msgs)
	})
}

// digest makes the schedule fire once, and returns what was posted. It puts
// the default schedule back, whatever happens.
func (s *stack) digest(ctx context.Context, p *proof) (posted []fakeworld.Message, err error) {
	w, err := s.client(ctx)
	if err != nil {
		return nil, err
	}
	before, err := w.Messages(ctx)
	if err != nil {
		return nil, err
	}
	p.logf("restarting the bot with DIGEST_SCHEDULE=@every 5s")
	defer func() {
		p.logf("restarting the bot with the default schedule")
		err = errors.Join(err, s.restartBot(ctx, defaultSchedule))
		if err == nil {
			err = s.ready(ctx)
		}
	}()
	if err := s.restartBot(ctx, "@every 5s"); err != nil {
		return nil, err
	}
	const quiet = 300 * time.Millisecond // between the messages of one digest
	since := time.Now()
	// Longer than two failing members take. A digest that cannot be built is
	// tried again only after a minute.
	err = s.poll(ctx, 90*time.Second, func() (bool, error) {
		msgs, err := w.Messages(ctx)
		if err != nil {
			return false, err
		}
		n, delivered := len(posted), false
		posted = nil
		for _, m := range msgs[len(before):] {
			if m.Kind == fakeworld.KindPost {
				posted = append(posted, m)
				delivered = delivered || !m.ReplyLost
			}
		}
		if len(posted) != n {
			since = time.Now()
		}
		return delivered && time.Since(since) > quiet, nil
	})
	if err != nil {
		got := cmp.Or(show(posted), "no post")
		return posted, fmt.Errorf("expected the scheduled digest in a channel; saw %s: %w. The bot's log is in %s", got, err, s.rel(s.path("logs")))
	}
	p.logf("the server received %d message(s):\n%s", len(posted), show(posted))
	return posted, nil
}

func (s *stack) linksCommand(ctx context.Context, out io.Writer) error {
	return s.command("links", out, func(p *proof) error {
		_, err := s.links(ctx, p)
		return err
	})
}

// links reads the table, by Discord ID, as "service name".
func (s *stack) links(ctx context.Context, p *proof) (map[string]string, error) {
	table, err := s.compose(ctx, "exec", "-T", "postgres", "psql", "-U", "postgres", "--csv", "-c",
		"SELECT discord_id, service, name FROM links ORDER BY discord_id")
	if err != nil {
		return nil, err
	}
	p.logf("the links table:\n%s", table)
	rows, err := csv.NewReader(strings.NewReader(table)).ReadAll()
	if err != nil {
		return nil, err
	}
	links := map[string]string{}
	for _, r := range rows[1:] {
		links[r[0]] = r[1] + " " + r[2]
	}
	return links, nil
}

func (s *stack) messagesCommand(ctx context.Context, out io.Writer) error {
	return s.command("messages", out, func(p *proof) error {
		w, err := s.client(ctx)
		if err != nil {
			return err
		}
		msgs, err := w.Messages(ctx)
		if err != nil {
			return err
		}
		p.logf("%d message(s) in the server\n%s", len(msgs), show(msgs))
		return s.saveAttachments(ctx, p, msgs)
	})
}

func (s *stack) faultCommand(ctx context.Context, out io.Writer, name string, on bool) error {
	return s.command("fault-"+filepath.Base(name), out, func(p *proof) error { return s.fault(ctx, p, name, on) })
}

func (s *stack) deleteChannelCommand(ctx context.Context, out io.Writer, name string) error {
	return s.command("delete-channel", out, func(p *proof) error { return s.deleteChannel(ctx, p, name) })
}

func (s *stack) deleteChannel(ctx context.Context, p *proof, name string) error {
	w, err := s.client(ctx)
	if err != nil {
		return err
	}
	p.logf("deleting the channel %s", name)
	return w.DeleteChannel(ctx, strings.TrimPrefix(name, "#"))
}

const faultDatabase = "database"

func (s *stack) fault(ctx context.Context, p *proof, name string, on bool) error {
	p.logf("fault %s: %s", name, map[bool]string{true: "on", false: "off"}[on])
	if name == faultDatabase {
		if on {
			_, err := s.compose(ctx, "stop", "postgres")
			return err
		}
		_, err := s.compose(ctx, "up", "-d", "--wait", "--no-deps", "postgres")
		return err
	}
	w, err := s.client(ctx)
	if err != nil {
		return err
	}
	if err := w.SetFault(ctx, fakeworld.Fault(name), on); err != nil {
		return fmt.Errorf("%w. The third fault is %s", err, faultDatabase)
	}
	return nil
}

func (s *stack) logsCommand(ctx context.Context, out io.Writer) error {
	if err := s.saveLogs(ctx); err != nil {
		return err
	}
	files, err := filepath.Glob(s.path("logs/bot-*.log"))
	if err != nil {
		return err
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		say(out, "== %s\n%s", s.rel(f), data)
	}
	return nil
}
