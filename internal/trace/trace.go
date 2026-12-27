// Package trace records what the bot did, and how long each step took, as
// OpenTelemetry spans. Until Setup is called, spans go nowhere and cost nothing.
//
// Spans are written by hand. The ready-made HTTP instrumentation records whole
// URLs, and those hold the Last.fm API key and Discord interaction tokens.
package trace

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// Setup sends spans to the collector named by the standard OTEL_EXPORTER_OTLP_*
// variables. A collector that is down only costs its spans. Call stop before
// exiting to send the last ones.
func Setup(ctx context.Context, log *slog.Logger, version string) (stop func(context.Context) error, err error) {
	exporter, err := otlptracehttp.New(ctx)
	if err != nil {
		return nil, fmt.Errorf("creating the trace exporter: %w", err)
	}
	// Later options win, so OTEL_SERVICE_NAME overrides the default name.
	res, err := resource.New(ctx,
		resource.WithAttributes(
			attribute.String("service.name", "lastfm-stats-discord"),
			attribute.String("service.version", version)),
		resource.WithTelemetrySDK(),
		resource.WithFromEnv())
	if err != nil {
		return nil, fmt.Errorf("describing this service for traces: %w", err)
	}
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) { log.Warn("sending traces", "err", err) }))
	provider := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exporter), sdktrace.WithResource(res))
	otel.SetTracerProvider(provider)
	return provider.Shutdown, nil
}

// Start begins a span as a child of the one in ctx. Call end exactly once, with
// the error the step finished with, or nil.
func Start(ctx context.Context, name string, attrs ...slog.Attr) (_ context.Context, end func(err error, attrs ...slog.Attr)) {
	ctx, span := otel.Tracer("github.com/andrewcgraves/lastfm-stats-discord").Start(ctx, name)
	span.SetAttributes(convert(attrs)...)
	return ctx, func(err error, attrs ...slog.Attr) {
		span.SetAttributes(convert(attrs)...)
		if err != nil {
			span.SetStatus(codes.Error, message(err))
		}
		span.End()
	}
}

// message is err's text without the URL of a failed request.
func message(err error) string {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Op + ": " + urlErr.Err.Error()
	}
	return err.Error()
}

func convert(attrs []slog.Attr) []attribute.KeyValue {
	out := make([]attribute.KeyValue, len(attrs))
	for i, a := range attrs {
		if a.Value.Kind() == slog.KindInt64 {
			out[i] = attribute.Int64(a.Key, a.Value.Int64())
		} else {
			out[i] = attribute.String(a.Key, a.Value.String())
		}
	}
	return out
}
