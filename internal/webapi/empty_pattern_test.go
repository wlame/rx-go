package webapi

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"testing"
)

// A parameter whose first value is empty is absent, so an empty first
// pattern is the missing-parameter 422; an empty pattern after another
// is the invalid-pattern 400 `pattern must not be empty`, on both trace
// routes.
func TestTrace_AnEmptyPatternBesideAnotherIs400(t *testing.T) {
	files := sandboxedFiles(t, map[string]string{"a.log": "LINE 1 ERROR a\nLINE 2 b\n"})
	ts := newServerWithRipgrep(t)
	path, _ := filepath.EvalSymlinks(files["a.log"])
	for _, route := range []string{"/v1/trace", "/v1/logs/trace"} {
		for _, tc := range []struct {
			patterns []string
			status   int
		}{
			{[]string{"ERROR", ""}, http.StatusBadRequest},
			{[]string{"", "ERROR"}, http.StatusUnprocessableEntity},
		} {
			query := url.Values{"path": {path}, "regexp": tc.patterns}
			status, _, body := getRaw(t, ts.URL+route+"?"+query.Encode())
			if status != tc.status {
				t.Errorf("%s %q: %d %s, want %d", route, tc.patterns, status, body, tc.status)
				continue
			}
			if tc.status == http.StatusBadRequest {
				var answer map[string]any
				_ = json.Unmarshal([]byte(body), &answer)
				if answer["detail"] != "pattern must not be empty" {
					t.Errorf("%s %q: detail %v", route, tc.patterns, answer["detail"])
				}
			}
		}
	}
}
