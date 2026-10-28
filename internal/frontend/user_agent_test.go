package frontend

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// Every request of a viewer download — the release lookup, the tarball,
// each redirect hop and the .sha256 sidecar — names rx and its version in
// User-Agent. Only the release lookup sends an Accept header, and none
// sends Accept-Encoding: the bytes are read as the server sends them.
func TestManager_EveryRequestOfADownloadSendsTheRxUserAgent(t *testing.T) {
	const userAgent = "rx/v1.4.0-3-gabc1234-dirty"
	bundle := buildFakeTarballV("0.9.5")
	sum := sha256.Sum256(bundle)

	type seen struct{ path, userAgent, accept, acceptEncoding string }
	var (
		mu       sync.Mutex
		requests []seen
		base     string
		port     string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, seen{r.URL.Path, r.Header.Get("User-Agent"), r.Header.Get("Accept"),
			strings.Join(r.Header.Values("Accept-Encoding"), ", ")})
		mu.Unlock()
		switch r.URL.Path {
		case fakeReleasesPath:
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"tag_name": "v0.9.5",
				"assets":   []map[string]any{{"name": "dist.tar.gz", "browser_download_url": base + "/a/dist.tar.gz"}},
			}})
		case "/a/dist.tar.gz":
			// The CDN hop: a name the test's resolver points at this server.
			http.Redirect(w, r, "http://cdn.test:"+port+"/b/dist.tar.gz", http.StatusFound)
		case "/b/dist.tar.gz":
			_, _ = w.Write(bundle)
		case "/a/dist.tar.gz.sha256":
			_, _ = w.Write([]byte(hex.EncodeToString(sum[:]) + "  dist.tar.gz\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	base = srv.URL
	_, port, _ = net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))

	resolver := &answers{names: map[string][][]string{"cdn.test": {{"127.0.0.1"}}}}
	m := NewManager(Config{
		CacheDir:   t.TempDir(),
		APIBase:    srv.URL,
		HTTPClient: newDownloadClient(resolver.resolve, tenIsInternal),
		Logger:     silentLog(),
		UserAgent:  userAgent,
	})
	m.envURL, m.envVersion = "", ""

	served, err := m.Ensure(context.Background())
	if err != nil || served.Reason != ServedInstalled {
		t.Fatalf("Ensure = %+v, %v; want the release installed", served, err)
	}
	want := []seen{
		{fakeReleasesPath, userAgent, "application/vnd.github+json", ""},
		{"/a/dist.tar.gz", userAgent, "", ""},
		{"/b/dist.tar.gz", userAgent, "", ""},
		{"/a/dist.tar.gz.sha256", userAgent, "", ""},
	}
	mu.Lock()
	defer mu.Unlock()
	if len(requests) != len(want) {
		t.Fatalf("requests = %+v, want %+v", requests, want)
	}
	for i := range want {
		if requests[i] != want[i] {
			t.Errorf("request %d = %+v, want %+v", i, requests[i], want[i])
		}
	}
}
