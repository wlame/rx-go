package webapi

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/wlame/rx-go/internal/prometheus"
)

// seriesAdded returns how much each series of family grew between two
// snapshots, keyed by the series' labels.
func seriesAdded(family string, before, after metricSnapshot) map[string]float64 {
	added := map[string]float64{}
	for key, value := range after[family] {
		if delta := value - before[family][key]; delta != 0 {
			added[key] = delta
		}
	}
	return added
}

// Every 422 of GET /v1/trace and GET /v1/samples is a client's mistake:
// the handler's own (a trace without a pattern or signatures) and the
// query check's (a word that is no boolean, a number past its range).
// Each counts one error on its route's request counter and one
// invalid_params, never internal_error.
func TestMetrics_Every422OfTraceAndSamplesCountsAsInvalidParams(t *testing.T) {
	prometheus.Enable()
	t.Cleanup(prometheus.Disable)
	logPath := filepath.Join(t.TempDir(), "app.log")
	if err := os.WriteFile(logPath, []byte("ERROR one\nINFO two\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	ts := newTestServer(t)

	before := snapshotMetrics(t)
	for _, query := range []struct {
		route  string
		values url.Values
	}{
		{"/v1/trace", url.Values{"path": {logPath}}},
		{"/v1/trace", url.Values{"path": {logPath}, "regexp": {"X"}, "ignore_case": {"maybe"}}},
		{"/v1/trace", url.Values{"path": {logPath}, "regexp": {"X"}, "context": {"101"}}},
		{"/v1/samples", url.Values{"path": {logPath}, "lines": {"1"}, "context": {"101"}}},
	} {
		target := ts.URL + query.route + "?" + query.values.Encode()
		if got := mustGet(t, target); got != http.StatusUnprocessableEntity {
			t.Fatalf("%s: status %d, want 422", target, got)
		}
	}
	after := snapshotMetrics(t)

	checks := []struct {
		family string
		want   map[string]float64
	}{
		{"rx_errors_total", map[string]float64{"error_type=invalid_params": 4}},
		{"rx_trace_requests_total", map[string]float64{"status=error": 3}},
		{"rx_samples_requests_total", map[string]float64{"status=error": 1}},
	}
	for _, check := range checks {
		if got := seriesAdded(check.family, before, after); !reflect.DeepEqual(got, check.want) {
			t.Errorf("%s grew by %v, want %v", check.family, got, check.want)
		}
	}
}
