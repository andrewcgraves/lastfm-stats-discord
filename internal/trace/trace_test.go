package trace_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"

	"github.com/andrewcgraves/lastfm-stats-discord/internal/trace"
	"github.com/andrewcgraves/lastfm-stats-discord/internal/tracetest"
)

func TestSpans(t *testing.T) {
	spans := tracetest.Record(t)
	ctx, endOuter := trace.Start(t.Context(), "outer", slog.String("service", "lastfm"))
	_, endInner := trace.Start(ctx, "inner")
	endInner(errors.New("no luck"), slog.Int("listens", 3))
	endOuter(nil)

	want := "outer > inner listens=3 !no luck\nouter service=lastfm"
	if got := strings.Join(spans(), "\n"); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

// discordgo returns errors that print the URL it called, token included.
func TestErrorsLeaveOutTheURL(t *testing.T) {
	spans := tracetest.Record(t)
	_, end := trace.Start(t.Context(), "post")
	end(errors.Join(&url.Error{Op: "Post", URL: "https://discord.test/webhooks/1/s3cret", Err: io.ErrUnexpectedEOF}))
	if got, want := spans()[0], "post !Post: unexpected EOF"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// Setup is configured the way every OpenTelemetry service is, and stop sends
// what has not been sent yet.
func TestSetupExports(t *testing.T) {
	bodies := make(chan string, 1)
	collector := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		bodies <- r.URL.Path + " " + string(body)
	}))
	defer collector.Close()
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", collector.URL)
	before := otel.GetTracerProvider()
	defer otel.SetTracerProvider(before)

	stop, err := trace.Setup(t.Context(), slog.New(slog.DiscardHandler), "v9")
	if err != nil {
		t.Fatal(err)
	}
	_, end := trace.Start(t.Context(), "digest build")
	end(nil)
	if err := stop(context.WithoutCancel(t.Context())); err != nil {
		t.Fatal(err)
	}
	got := <-bodies // protobuf, in which strings are readable as they are
	for _, want := range []string{"/v1/traces ", "digest build", "lastfm-stats-discord", "v9"} {
		if !strings.Contains(got, want) {
			t.Errorf("export is missing %q: %q", want, got)
		}
	}
}
