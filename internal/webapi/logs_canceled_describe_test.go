package webapi

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/wlame/rx-go/internal/paths"
	"github.com/wlame/rx-go/internal/prometheus"
	"github.com/wlame/rx-go/internal/tasks"
)

// chainForCancel writes a two-part chain app.log, app.log.1 into a
// directory the sandbox holds, and returns the chain's handle.
func chainForCancel(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	parts := map[string]string{
		"app.log.1": "2026-01-01T00:00:01Z LINE 1\n2026-01-01T00:00:02Z LINE 2\n",
		"app.log":   "2026-01-01T00:00:03Z LINE 3\n",
	}
	for name, body := range parts {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := paths.SetSearchRoots([]string{dir}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(paths.Reset)
	return filepath.Join(dir, "app.log")
}

// A client that goes away while GET /v1/logs/chain or POST
// /v1/logs/index describes the chain gets no answer: the describe's
// cancel is answered as a server error, which the request log and
// rx_http_responses_total report as 499, as on every other route. A
// client error such as 403 would be logged and counted as a refusal that
// never happened.
func TestChainDescribeWhoseClientWentAwayIsLoggedAndCountedAs499(t *testing.T) {
	prometheus.Enable()
	t.Cleanup(prometheus.Disable)
	t.Setenv("RX_CACHE_DIR", t.TempDir())
	handle := chainForCancel(t)
	query := url.Values{"path": {handle}}.Encode()

	for _, route := range []struct{ method, endpoint string }{
		{http.MethodGet, "/v1/logs/chain"},
		{http.MethodPost, "/v1/logs/index"},
	} {
		t.Run(route.endpoint, func(t *testing.T) {
			var logs bytes.Buffer
			manager := tasks.New(tasks.Config{})
			srv := NewServer(Config{
				AppVersion:  "unit-test",
				TaskManager: manager,
				Logger:      slog.New(slog.NewJSONHandler(&logs, nil)),
			})
			t.Cleanup(func() { awaitEveryTask(t, manager) })
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			req := httptest.NewRequest(route.method, route.endpoint+"?"+query, nil).WithContext(ctx)
			before := snapshotMetrics(t)

			srv.ServeHTTP(httptest.NewRecorder(), req)

			after := snapshotMetrics(t)
			if got := loggedStatuses(t, &logs); !reflect.DeepEqual(got, []int{499}) {
				t.Errorf("http_request statuses logged = %v, want [499]", got)
			}
			want := map[string]float64{"endpoint=" + route.endpoint + ",method=" + route.method + ",status_code=499": 1}
			if got := responsesAdded(before, after); !reflect.DeepEqual(got, want) {
				t.Errorf("rx_http_responses_total grew by %v, want %v", got, want)
			}
		})
	}
}

// A path outside the roots is still refused with 403, and a live
// request is answered.
func TestChainDescribeOutsideTheRootsStays403(t *testing.T) {
	t.Setenv("RX_CACHE_DIR", t.TempDir())
	handle := chainForCancel(t)
	ts := newTestServer(t)

	outside := url.Values{"path": {"/elsewhere/app.log"}}.Encode()
	if got := mustGet(t, ts.URL+"/v1/logs/chain?"+outside); got != http.StatusForbidden {
		t.Errorf("outside the roots: status %d, want 403", got)
	}
	inside := url.Values{"path": {handle}}.Encode()
	if got := mustGet(t, ts.URL+"/v1/logs/chain?"+inside); got != http.StatusOK {
		t.Errorf("a live request: status %d, want 200", got)
	}
}
