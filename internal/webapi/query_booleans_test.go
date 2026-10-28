package webapi

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

// A boolean query parameter reads the grammar of the RX_* switches
// widened by t and f, in any letter case; any other word is still huma's
// 422, and an empty value is the default, false.
func TestTrace_ABooleanQueryParameterReadsTheEnvironmentWords(t *testing.T) {
	files := sandboxedFiles(t, map[string]string{"a.log": "needle one\nNEEDLE two\nhay\n"})
	ts := newServerWithRipgrep(t)
	path, _ := filepath.EvalSymlinks(files["a.log"])
	base := ts.URL + "/v1/trace?path=" + path + "&regexp=needle&ignore_case="
	matchesOf := func(word string) (int, int, string) {
		status, _, body := getRaw(t, base+word)
		var answer struct {
			Matches []any `json:"matches"`
		}
		_ = json.Unmarshal([]byte(body), &answer)
		return status, len(answer.Matches), body
	}
	for word, want := range map[string]int{
		"yes": 2, "ON": 2, "tRuE": 2, "T": 2, "t": 2, "1": 2, "true": 2, "True": 2,
		"No": 1, "off": 1, "FALSE": 1, "f": 1, "F": 1, "0": 1, "false": 1, "": 1,
	} {
		if status, got, body := matchesOf(word); status != http.StatusOK || got != want {
			t.Errorf("ignore_case=%s: %d, %d matches; want 200, %d (%s)", word, status, got, want, body)
		}
	}
	for _, word := range []string{"maybe", "y", "n", "2", "%20yes", "on%00", "%C4%B0", "yess"} {
		status, _, body := getRaw(t, base+word)
		if status != http.StatusUnprocessableEntity || !strings.Contains(body, "invalid boolean (query.ignore_case)") {
			t.Errorf("ignore_case=%s: %d %s, want 422 invalid boolean", word, status, body)
		}
	}
}

// Every boolean query parameter of the document names the grammar in
// its description and its schema's.
func TestOpenAPI_EveryBooleanQueryParameterNamesTheGrammar(t *testing.T) {
	ts := newTestServer(t)
	status, _, body := getRaw(t, ts.URL+"/openapi.json")
	if status != http.StatusOK {
		t.Fatalf("openapi.json: %d", status)
	}
	var doc struct {
		Paths map[string]map[string]struct {
			Parameters []struct {
				Name        string `json:"name"`
				In          string `json:"in"`
				Description string `json:"description"`
				Schema      struct {
					Type        json.RawMessage `json:"type"`
					Description string          `json:"description"`
				} `json:"schema"`
			} `json:"parameters"`
		} `json:"paths"`
	}
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatal(err)
	}
	const sentence = "Reads `true`, `yes`, `on`, `1` or `t` and `false`, `no`, `off`, `0` or `f`, in any letter case; an empty value is the default, `false`."
	count := 0
	for path, operations := range doc.Paths {
		for method, operation := range operations {
			for _, p := range operation.Parameters {
				if p.In != "query" || string(p.Schema.Type) != `"boolean"` {
					continue
				}
				count++
				if !strings.HasSuffix(p.Description, ". "+sentence) || p.Schema.Description != p.Description {
					t.Errorf("%s %s %s: %q / %q", method, path, p.Name, p.Description, p.Schema.Description)
				}
			}
		}
	}
	if count != 18 {
		t.Errorf("%d boolean query parameters, want 18", count)
	}
}
