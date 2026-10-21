package frontend

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The cache alone (`rx serve --skip-frontend`) holds a viewer to the
// version range: one outside it is withheld, its files left in place.
// A version that does not parse ("custom", from RX_FRONTEND_URL) counts
// as inside, as it does everywhere else.
func TestCached_WithholdsAViewerOutsideTheRange(t *testing.T) {
	for _, tc := range []struct {
		version  string
		isServed bool
	}{
		{"0.7.0", false},
		{"0.10.0", false},
		{"0.11.0", false},
		{"0.9.5", true},
		{"custom", true},
	} {
		t.Run(tc.version, func(t *testing.T) {
			dir := t.TempDir()
			seedCache(t, dir, tc.version, time.Time{})
			m := managerFor(dir, "http://127.0.0.1:0", &strings.Builder{})

			served := m.Cached()

			want := Served{Reason: ServedNone}
			if tc.isServed {
				want = Served{Version: tc.version, Reason: ServedFromCache}
			}
			if served != want {
				t.Errorf("Cached() = %+v, want %+v", served, want)
			}
			if m.IsAvailable() != tc.isServed {
				t.Errorf("IsAvailable() = %v, want %v", m.IsAvailable(), tc.isServed)
			}
			if _, err := os.Stat(filepath.Join(dir, "index.html")); err != nil {
				t.Errorf("a withheld viewer's files must stay: %v", err)
			}
		})
	}
}

// A failed RX_FRONTEND_URL download falls back to the cache by the same
// rule as --skip-frontend (RX_FRONTEND_VERSION shares the fallback; its
// URL is GitHub's, which no test asks).
func TestEnsure_AFailedOverrideFallsBackToTheCacheInsideTheRange(t *testing.T) {
	gone := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(gone.Close)
	for _, tc := range []struct {
		name, version string
		isServed      bool
	}{
		{"url below the range", "0.7.0", false},
		{"url above the range", "0.11.0", false},
		{"url inside the range", "0.9.5", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			seedCache(t, dir, tc.version, time.Time{})
			m := managerFor(dir, gone.URL, &strings.Builder{})
			m.envURL = gone.URL + "/dist.tar.gz"

			served, err := m.Ensure(context.Background())

			if err == nil {
				t.Fatal("Ensure: want the download's error")
			}
			if (served.Reason == ServedFromCache) != tc.isServed || m.IsAvailable() != tc.isServed {
				t.Errorf("served %+v, available %v; want served from the cache = %v", served, m.IsAvailable(), tc.isServed)
			}
		})
	}
}

// tarballOf builds a gzipped tarball holding the given regular files
// (a name ending in "/" is a directory).
func tarballOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		hdr := &tar.Header{Name: name, Mode: 0o600, Size: int64(len(body)), Typeflag: tar.TypeReg}
		if strings.HasSuffix(name, "/") {
			hdr = &tar.Header{Name: name, Mode: 0o700, Typeflag: tar.TypeDir}
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// A downloaded bundle that holds no viewer (no index.html file and
// assets/ directory) is refused before the cached viewer is touched; the
// cache, its metadata and nothing else stay, and staging is removed.
func TestEnsure_ABundleWithoutAViewerKeepsTheCache(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"nothing but version.json": {"version.json": `{"version":"0.9.9"}`},
		"no assets":                {"index.html": "<html></html>"},
		"no index.html":            {"assets/": "", "assets/app.js": "x"},
		"index.html a directory":   {"index.html/": "", "assets/": ""},
	} {
		t.Run(name, func(t *testing.T) {
			bundle := tarballOf(t, files)
			sum := sha256.Sum256(bundle)
			srv := bundleServer(t, bundle, hex.EncodeToString(sum[:])+"  dist.tar.gz\n")
			dir := t.TempDir()
			seedCache(t, dir, "0.9.1", time.Time{})
			m := managerFor(dir, "http://127.0.0.1:0", &strings.Builder{})
			m.envURL = srv.URL + "/dist.tar.gz"

			served, err := m.Ensure(context.Background())

			if err == nil || err.Error() != "bundle holds no viewer (index.html and assets/)" {
				t.Fatalf("Ensure error = %v, want the bundle refused", err)
			}
			if served != (Served{Version: "0.9.1", Reason: ServedFromCache}) {
				t.Errorf("served %+v, want the cached v0.9.1", served)
			}
			if got := servedIndex(t, dir); got != "<html>0.9.1</html>" {
				t.Errorf("index.html = %q, want the cached viewer's", got)
			}
			if _, err := os.Stat(filepath.Join(dir, stagingDirName)); !os.IsNotExist(err) {
				t.Errorf("staging left behind: %v", err)
			}
		})
	}
}
