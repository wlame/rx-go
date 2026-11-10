package webapi

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/wlame/rx-go/internal/prometheus"
	"github.com/wlame/rx-go/pkg/rxtypes"
)

// errorTypeByStatus maps an HTTP status onto the rx_errors_total
// error_type label. The vocabulary is rx-python's — see its
// prom.record_error call sites in src/rx/web.py — so one alert rule and
// one dashboard panel work against either backend.
var errorTypeByStatus = map[int]string{
	http.StatusBadRequest:          "invalid_params",
	http.StatusForbidden:           "access_denied",
	http.StatusNotFound:            "file_not_found",
	http.StatusConflict:            "invalid_params",
	http.StatusUnprocessableEntity: "invalid_params",
	http.StatusServiceUnavailable:  "service_unavailable",
	http.StatusInternalServerError: "internal_error",
}

// metricErrorTyper is implemented by an error that knows which
// rx_errors_total bucket it belongs in, for the cases the status code
// cannot distinguish.
type metricErrorTyper interface {
	MetricErrorType() string
}

// errorTypeOf classifies err for the rx_errors_total label. An error
// that names its own type wins; otherwise the status code decides.
// Anything unrecognized counts as internal_error rather than going
// uncounted — a silent bucket is worse than a coarse one.
func errorTypeOf(err error) string {
	var typed metricErrorTyper
	if errors.As(err, &typed) {
		if t := typed.MetricErrorType(); t != "" {
			return t
		}
	}
	var status huma.StatusError
	if errors.As(err, &status) {
		if t, ok := errorTypeByStatus[status.GetStatus()]; ok {
			return t
		}
	}
	return "internal_error"
}

// recordEndpoint counts one request against an endpoint counter, and on
// failure against rx_errors_total as well.
//
// Handlers call this from a single deferred site rather than at each
// return, so a request is counted exactly once no matter which of the
// handler's many exit paths it takes — the shape that let the counters
// fall out of use in the first place.
//
// count is the per-endpoint helper (prometheus.RecordTraceRequest and
// friends); the status label is "success" or "error", as rx-python
// spells it, or "canceled" for a failure the request log reports as
// statusClientClosedRequest: a server error written after the client
// went away (ctx canceled). A canceled request is not a server error,
// so it never reaches rx_errors_total.
func recordEndpoint(ctx context.Context, count func(status string), err error) {
	// Tell countRefusedQuery, when it wraps this request, that the
	// handler counted it.
	if counted, ok := ctx.Value(endpointCountedKey{}).(*bool); ok {
		*counted = true
	}
	if err != nil && reportedStatus(ctx, errorStatus(err)) == statusClientClosedRequest {
		count("canceled")
		return
	}
	if err != nil {
		count("error")
		prometheus.RecordError(errorTypeOf(err))
		return
	}
	count("success")
}

// endpointCountedKey is the context key under which countRefusedQuery
// leaves a *bool that recordEndpoint sets once the handler counted the
// request.
type endpointCountedKey struct{}

// countRefusedQuery returns a huma operation middleware that counts a
// request huma refused before its handler ran (a query parameter that
// fails its check: a word that is no boolean, a number past its range)
// as recordEndpoint counts a handler's failure: one error on the
// route's counter (count) and one rx_errors_total by the status huma
// wrote, invalid_params for its 422.
//
// Go note: huma runs an operation's middlewares around the whole
// operation, parameter parsing included, so next returns after huma
// wrote either its refusal or the handler's answer. The handler's own
// deferred recordEndpoint sets the flag; a request whose flag is still
// false after next never reached the handler.
func countRefusedQuery(count func(status string)) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		counted := false
		next(huma.WithValue(ctx, endpointCountedKey{}, &counted))
		if counted || ctx.Status() < http.StatusBadRequest {
			return
		}
		recordEndpoint(ctx.Context(), count, &apiError{Status: ctx.Status()})
	}
}

// errorStatus is the HTTP status huma writes for a handler's error: the
// status the error carries, or 500 for an error that carries none.
func errorStatus(err error) int {
	var status huma.StatusError
	if errors.As(err, &status) {
		return status.GetStatus()
	}
	return http.StatusInternalServerError
}

// pathKindByExtension maps a file extension onto the trace-duration
// path_kind label. The three kinds have order-of-magnitude different
// costs, so one undifferentiated latency histogram would hide which
// kind a slow request hit.
var pathKindByExtension = map[string]string{
	".zst":  "seekable",
	".zstd": "seekable",
	".gz":   "compressed",
	".bz2":  "compressed",
	".xz":   "compressed",
	".lz4":  "compressed",
	// A journal is read from its start through the journal reader, as a
	// stream-compressed file is through its decoder.
	".journal": "compressed",
}

// pathKindOf labels a request by the most expensive path it touches: a
// request that reads one compressed file among ten plain ones is paced
// by the compressed one.
func pathKindOf(paths []string) string {
	for _, p := range paths {
		if kind, ok := pathKindByExtension[strings.ToLower(filepath.Ext(p))]; ok {
			return kind
		}
	}
	return "regular"
}

// observeTraceDuration records how long a successful trace took.
func observeTraceDuration(paths []string, start time.Time) {
	prometheus.RecordTraceDuration(pathKindOf(paths), time.Since(start))
}

// observeTraceResult records what one answered trace request found: its
// pattern count, its match count, whether the max_results cap was
// reached, and how many files it skipped. rx-python reports the same
// families from the same values.
func observeTraceResult(resp *rxtypes.TraceResponse) {
	prometheus.RecordPatternsPerRequest(len(resp.Patterns))
	prometheus.RecordMatchesPerRequest(len(resp.Matches))
	if resp.MaxResults != nil && len(resp.Matches) >= *resp.MaxResults {
		prometheus.RecordMaxResultsLimited()
	}
	prometheus.AddFilesSkipped(len(resp.SkippedFiles))
}

// observeSamplesResult records one answered samples request: how long it
// took since start, how many offsets or lines it asked for, and the
// context it gave before and after each.
func observeSamplesResult(start time.Time, positions, before, after int) {
	prometheus.RecordSamplesDuration(time.Since(start))
	prometheus.RecordSamplesOffsets(positions)
	prometheus.RecordContextBefore(before)
	prometheus.RecordContextAfter(after)
}
