// Package tracetest shows a test the spans the code under test recorded.
package tracetest

import (
	"fmt"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// Record collects spans until the test ends. The returned function lists the
// finished ones, in the order they finished, as "parent > name key=value !error".
// Spans are process-wide, so do not use it in parallel tests.
func Record(t *testing.T) func() []string {
	t.Helper()
	recorder := tracetest.NewSpanRecorder()
	before := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
	t.Cleanup(func() { otel.SetTracerProvider(before) })

	return func() []string {
		names := map[string]string{}
		for _, s := range recorder.Started() {
			names[s.SpanContext().SpanID().String()] = s.Name()
		}
		var out []string
		for _, s := range recorder.Ended() {
			line := s.Name()
			if parent := names[s.Parent().SpanID().String()]; parent != "" {
				line = parent + " > " + line
			}
			for _, a := range s.Attributes() {
				line += fmt.Sprintf(" %s=%s", a.Key, a.Value.String())
			}
			if s.Status().Code == codes.Error {
				line += " !" + s.Status().Description
			}
			out = append(out, line)
		}
		return out
	}
}
