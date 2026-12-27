package redact_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"strings"
	"testing"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/redact"
)

func failed(op, secret string) error {
	return &url.Error{Op: op, URL: "https://discord.test/webhooks/1/" + secret, Err: io.ErrUnexpectedEOF}
}

func TestError(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"no URL":  {errors.New("boom"), "boom"},
		"bare":    {failed("Post", "s3cret"), "Post: unexpected EOF"},
		"wrapped": {fmt.Errorf("message 1: %w", failed("Post", "s3cret")), "message 1: Post: unexpected EOF"},
		"joined": {
			fmt.Errorf("both: %w", errors.Join(failed("Get", "s3cret"), failed("Patch", "s3cret2"))),
			"both: Get: unexpected EOF\nPatch: unexpected EOF",
		},
	} {
		if got := redact.Error(tc.err); got != tc.want {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
}

func TestAttrCoversEveryLogLine(t *testing.T) {
	var out bytes.Buffer
	log := slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{ReplaceAttr: redact.Attr})).With("component", "discord")
	log.Error("editing interaction response", "err", failed("Patch", "s3cret"), "attempt", 2)
	if got := out.String(); strings.Contains(got, "s3cret") || !strings.Contains(got, `err="Patch: unexpected EOF" attempt=2`) {
		t.Fatalf("log line = %s", got)
	}
}
