package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/fakeworld"
)

// proof is the transcript of one command or journey: what was done and what
// was seen.
type proof struct {
	path string // relative to the repo
	mu   sync.Mutex
	file *os.File
	out  io.Writer
}

// newProof starts .verify/<run>/<name>.txt and repeats it to echo.
func (s *stack) newProof(name string, echo io.Writer) (*proof, error) {
	path := s.path(name + ".txt")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	return &proof{path: s.rel(path), file: f, out: io.MultiWriter(f, echo)}, nil
}

func (p *proof) Close() error { return p.file.Close() }

func (p *proof) logf(format string, args ...any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	say(p.out, format, args...)
}

// check records one expectation. A failure says what was expected and seen.
func (p *proof) check(ok bool, want, got string) error {
	if ok {
		p.logf("  ok   %s", want)
		return nil
	}
	p.logf("  FAIL %s\n       saw: %s", want, got)
	return fmt.Errorf("expected %s; saw %s", want, got)
}

// say prints a line. A reader that has gone away is not a failed check.
func say(out io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(out, format+"\n", args...)
}

// command runs fn with a transcript that is also printed, and says where the
// transcript is.
func (s *stack) command(name string, out io.Writer, fn func(*proof) error) error {
	p, err := s.newProof(time.Now().Format("150405.000")+"-"+name, out)
	if err != nil {
		return err
	}
	err = fn(p)
	if err != nil {
		say(p.file, "FAILED: %v", err) // main prints it
	}
	say(out, "\nevidence: %s", p.path)
	return errors.Join(err, p.Close())
}

// show prints messages roughly the way Discord lays them out, with the text
// exactly as the bot sent it.
func show(msgs []fakeworld.Message) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, "  | "+format+"\n", args...) }
	for _, m := range msgs {
		fmt.Fprintf(&b, "  %s %s in #%s", m.Kind, m.ID, m.Channel)
		if m.Ephemeral {
			b.WriteString(" (only this member sees it)")
		}
		if m.ReplyLost {
			b.WriteString(" (the bot never got Discord's answer)")
		}
		b.WriteString("\n")
		if m.Thinking {
			line("the bot is thinking...")
		}
		for text := range strings.Lines(m.Content) {
			line("%s", strings.TrimRight(text, "\n"))
		}
		for _, e := range m.Embeds {
			line("[embed] %s", e.Title)
			for text := range strings.Lines(e.Description) {
				line("  %s", strings.TrimRight(text, "\n"))
			}
			for _, f := range e.Fields {
				line("  %s: %s", f.Name, f.Value)
			}
			if e.Image != nil {
				line("  (image %s)", e.Image.URL)
			}
			if e.Footer != nil {
				line("  %s", e.Footer.Text)
			}
		}
		for _, a := range m.Attachments {
			line("[file] %s, %s, %d bytes", a.Filename, a.ContentType, a.Size)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}
