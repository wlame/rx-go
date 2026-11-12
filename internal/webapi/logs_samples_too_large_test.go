package webapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/ulikunitz/xz"

	"github.com/wlame/rx-go/internal/compression"
	"github.com/wlame/rx-go/internal/paths"
	"github.com/wlame/rx-go/internal/testutil/xzfile"
)

// chainLines is n lines of a chain part, each with its own timestamp,
// numbered from first.
func chainLines(first, n int) []byte {
	var b bytes.Buffer
	for i := range n {
		fmt.Fprintf(&b, "2031-12-17 07:%02d:%02d.000 INFO LINE %d\n", (first+i)/60%60, (first+i)%60, first+i)
	}
	return b.Bytes()
}

// A part whose text needs more than 128 MiB at once to decode is refused
// with 400 naming that part, as the request would name it (the handle's
// directory as given, the part's name after it), not the chain's handle:
// big.log.2.xz holds a block whose header declares a 256 MiB dictionary.
// The chain is pending, so the part is read alone.
func TestLogSamples_APartTooLargeToDecodeIsNamedInTheRefusal(t *testing.T) {
	t.Setenv("RX_CACHE_DIR", t.TempDir())
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := paths.SetSearchRoots([]string{root}); err != nil {
		t.Fatalf("set roots: %v", err)
	}
	t.Cleanup(paths.Reset)
	files := map[string][]byte{
		"big.log.2.xz": xzfile.WithDictionaryCode(t, xzfile.Encode(t, chainLines(0, 3), xz.WriterConfig{}), 0, 32),
		"big.log.1":    chainLines(600, 3),
		"big.log":      chainLines(1200, 3),
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(root, name), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ts := newTestServer(t)

	query := url.Values{"path": {filepath.Join(root, "big.log")}, "part": {"big.log.2.xz"}, "lines": {"2"}}
	resp, err := http.Get(ts.URL + "/v1/logs/samples?" + query.Encode())
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d (%s), want 400", resp.StatusCode, body)
	}
	var refusal struct {
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(body, &refusal); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	want := compression.TooLargeToDecodeReason + ": " + filepath.Join(root, "big.log.2.xz")
	if refusal.Detail != want {
		t.Errorf("detail %q, want %q", refusal.Detail, want)
	}
}

func TestRefusedPath(t *testing.T) {
	cases := []struct{ handle, part, want string }{
		{"/x/app.log", "app.log.2.zst", "/x/app.log.2.zst"},
		{"logs/app.log", "app.log.1.xz", "logs/app.log.1.xz"},
		{"app.log", "app.log.2.zst", "app.log.2.zst"},
		{"/x/app.log", "", "/x/app.log"},
	}
	for _, c := range cases {
		if got := refusedPath(c.handle, c.part); got != c.want {
			t.Errorf("refusedPath(%q, %q) = %q, want %q", c.handle, c.part, got, c.want)
		}
	}
}
