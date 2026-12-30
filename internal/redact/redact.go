// Package redact keeps secrets in request URLs out of logs and traces. Go's
// HTTP client puts the whole URL in its errors, and the URLs this bot calls hold
// the Last.fm API key and Discord interaction tokens.
package redact

import (
	"errors"
	"log/slog"
	"net/url"
	"strings"
)

// Error is err's text without the URL of any failed request.
func Error(err error) string {
	text := err.Error()
	for _, failed := range requests(err) {
		text = strings.ReplaceAll(text, failed.Error(), failed.Op+": "+failed.Err.Error())
	}
	return text
}

// Attr is a slog.HandlerOptions.ReplaceAttr that applies Error to every error.
func Attr(_ []string, a slog.Attr) slog.Attr {
	if err, ok := a.Value.Any().(error); ok {
		return slog.String(a.Key, Error(err))
	}
	return a
}

// requests finds every url.Error in err, also inside errors.Join.
func requests(err error) []*url.Error {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		var out []*url.Error
		for _, e := range joined.Unwrap() {
			out = append(out, requests(e)...)
		}
		return out
	}
	if failed, ok := err.(*url.Error); ok { //nolint:errorlint // this walks the tree itself
		return []*url.Error{failed}
	}
	if inner := errors.Unwrap(err); inner != nil {
		return requests(inner)
	}
	return nil
}
