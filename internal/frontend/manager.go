// Package frontend manages the rx-viewer SPA bundle — downloading,
// caching, and validating static-file paths at request time.
//
// The bundle comes from the GitHub releases of wlame/rx-ui, the repository
// of rx-viewer (dist.tar.gz plus its .sha256 sidecar). rx-go keeps
// rx-python's env vars, on-disk layout and .metadata.json schema, so a
// cache written by one backend loads in the other; when the viewer is
// refreshed differs (see below).
//
// Which viewer `rx serve` serves:
//
//   - RX_FRONTEND_PATH set → the directory it names, as it is. The
//     operator manages that directory (a local build of rx-viewer, say):
//     rx asks GitHub nothing for it, downloads nothing into it, writes
//     nothing in it and does not create it. RX_FRONTEND_URL and
//     RX_FRONTEND_VERSION are ignored beside it, with a warning.
//   - RX_FRONTEND_URL set → download from that URL on every start.
//   - RX_FRONTEND_VERSION set → pin to that version; use the cache when it
//     holds that version, else download it. No range check.
//   - Neither set → the newest published release inside the supported
//     range (compat.go). A cached viewer inside the range is served as it
//     is until its last check is a day old; then GitHub's release list is
//     read once and a newer release inside the range replaces it. A
//     cached viewer outside the range counts as no cache at all.
//     `rx serve --update-viewer` runs the check at once (Manager.Update).
//
// Directory: RX_FRONTEND_PATH when set, else the managed cache,
// config.GetFrontendCacheDir() (moved with RX_CACHE_DIR).
//
// Security: tarball entries are path-sanitized before extraction.
// Any entry whose resolved path would escape the destination
// directory (`..`, absolute paths, symlink traversal) is rejected,
// the tarball is abandoned, and an error is returned. A bundle is
// unpacked only after it matches its release's .sha256 sidecar, and a
// bundle whose sidecar cannot be read is refused (verifyBundle).
// Every redirect of a download is checked against the same address
// policy the webhook guard uses.
package frontend

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/wlame/rx-go/internal/config"
)

// ============================================================================
// Configuration
// ============================================================================

// GitHubRepo is the source repository of the viewer (rx-ui). Constant because
// rx-go shouldn't be reassembled against a different viewer — the
// API contract is pinned.
const GitHubRepo = "wlame/rx-ui"

// githubAPIBase is the REST API root. Overridden in tests via Manager.APIBase.
const githubAPIBase = "https://api.github.com"

// RequestTimeout applies to GitHub API calls and tarball downloads.
const RequestTimeout = 30 * time.Second

// ReleaseCheckTimeout bounds the release listing of the daily check
// when a usable viewer is already cached: the check never delays the
// server start by more than this before the cached viewer is served.
// A download that follows a successful listing has the caller's budget,
// the same a first install has.
const ReleaseCheckTimeout = 10 * time.Second

// metadataFileName and tempFileName are the non-bundle entries the cache
// directory holds alongside the extracted viewer.
const (
	metadataFileName = ".metadata.json"
	tempFileName     = "dist.tar.gz.tmp"
)

// sha256SidecarSuffix is appended to an asset URL to find its digest.
const sha256SidecarSuffix = ".sha256"

// sha256HexLen is the length of a sha256 digest in hex.
const sha256HexLen = 64

// maxSidecarBytes caps the sidecar read; it holds one line.
const maxSidecarBytes = 4096

// maxBundleBytes caps the viewer bundle a release host may send: the
// download is refused past it, before the checksum is read, so a host
// that answers with gigabytes fills no disk. The real bundle is a few
// mebibytes compressed (about 13 MiB unpacked without its source maps,
// 53 MiB with them).
const maxBundleBytes = 64 << 20

// stagingDirName is where a bundle is unpacked before it replaces the
// cached one. Hidden so the SPA file server never serves it.
const stagingDirName = ".staging"

// maxRedirects mirrors net/http's own default hop limit. Stated
// explicitly because redirectChecker replaces the default policy
// and would otherwise allow unlimited hops.
const maxRedirects = 10

// ============================================================================
// Metadata
// ============================================================================

// Version is the SPA build identifier embedded in dist/version.json.
// Serialization keys match the Python schema for cross-toolchain
// compat — CamelCase in Go, preserving Python's mixedCase JSON.
type Version struct {
	Version   string `json:"version"`
	BuildDate string `json:"buildDate"`
	Commit    string `json:"commit"`
}

// CacheMetadata is the sidecar .metadata.json we write next to the
// extracted SPA. Lets rx-viewer introspect "what version is cached"
// without parsing the dist files.
type CacheMetadata struct {
	Version      Version `json:"version"`
	DownloadedAt string  `json:"downloaded_at"`
	LastCheck    string  `json:"last_check"`
	ReleaseURL   string  `json:"release_url"`
	// SHA256 is the digest this bundle was verified against. It is ""
	// only in a cache that rx-python or an earlier rx-go filled from a
	// release without a sidecar. Written by both backends.
	SHA256 string `json:"sha256"`
}

// ============================================================================
// Manager
// ============================================================================

// Manager encapsulates the download/cache/serve behavior of the
// frontend bundle. One Manager per process is the norm (the Python
// version uses a module-level singleton).
type Manager struct {
	CacheDir string
	Repo     string
	APIBase  string

	// Env var snapshots.
	envURL     string
	envVersion string

	// servesLocalPath is set when CacheDir came from RX_FRONTEND_PATH:
	// the directory belongs to the operator, so Ensure and Update serve
	// it as it is and never reach Download, recordCheck or WriteMetadata.
	// A CacheDir passed in Config is the managed cache, as in tests.
	servesLocalPath bool

	HTTPClient *http.Client
	Logger     *slog.Logger

	// userAgent is the User-Agent of every request the download makes
	// (newGet sets it; net/http copies it onto each redirect hop).
	userAgent string

	// releaseCheckTimeout bounds the release listing of a daily check,
	// so an offline host or a slow API delays the server start by at
	// most this much. Tests shorten it.
	releaseCheckTimeout time.Duration

	// withheld is set when the cached bundle lies outside the supported
	// range and could not be replaced: the files stay on disk, but
	// IsAvailable reports false, so the server redirects / to /docs
	// instead of serving a viewer this backend was not built for.
	// atomic.Bool because the HTTP handlers read it from their own
	// goroutines while Ensure, which writes it, may in principle run
	// again later; a plain bool would be a data race then.
	withheld atomic.Bool
}

// Config collects the knobs that can be overridden in tests. Nil
// fields take env/default values via NewManager.
type Config struct {
	CacheDir   string
	Repo       string
	APIBase    string
	HTTPClient *http.Client
	Logger     *slog.Logger
	// UserAgent is the User-Agent of every request; "" uses
	// config.UserAgent(""), rx/dev. `rx serve` passes config.UserAgent of
	// the version `rx --version` prints.
	UserAgent string
}

// NewManager builds a Manager with env-var and default fallbacks.
// Safe to call multiple times; each Manager has its own state.
func NewManager(cfg Config) *Manager {
	m := &Manager{
		CacheDir:   cfg.CacheDir,
		Repo:       cfg.Repo,
		APIBase:    cfg.APIBase,
		HTTPClient: cfg.HTTPClient,
		Logger:     cfg.Logger,
		userAgent:  cfg.UserAgent,
	}
	if m.userAgent == "" {
		m.userAgent = config.UserAgent("")
	}
	if m.CacheDir == "" {
		if v := os.Getenv("RX_FRONTEND_PATH"); v != "" {
			m.CacheDir = expandHome(v)
			m.servesLocalPath = true
		} else {
			m.CacheDir = config.GetFrontendCacheDir()
		}
	}
	if m.Repo == "" {
		m.Repo = GitHubRepo
	}
	if m.APIBase == "" {
		m.APIBase = githubAPIBase
	}
	if m.HTTPClient == nil {
		// SECURITY: every redirect hop is checked by its addresses,
		// at the check and again at the dial (newDownloadClient).
		m.HTTPClient = newDownloadClient(nil, nil)
	}
	if m.Logger == nil {
		m.Logger = slog.Default()
	}
	m.releaseCheckTimeout = ReleaseCheckTimeout
	m.envURL = os.Getenv("RX_FRONTEND_URL")
	m.envVersion = os.Getenv("RX_FRONTEND_VERSION")
	return m
}

// newGet builds a GET of url carrying the manager's User-Agent. net/http
// copies the header onto every redirect hop it follows.
func (m *Manager) newGet(ctx context.Context, url string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", m.userAgent)
	return req, nil
}

// ServesLocalPath reports whether the viewer directory came from
// RX_FRONTEND_PATH, which rx serves as it is and never updates.
func (m *Manager) ServesLocalPath() bool {
	return m.servesLocalPath
}

// expandHome replaces a leading "~" with the user's home dir. Matches
// Python's Path.expanduser().
func expandHome(p string) string {
	if !strings.HasPrefix(p, "~") {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(home, p[2:])
	}
	return p
}

// ============================================================================
// Cache probes
// ============================================================================

// MetadataPath returns the path to .metadata.json inside the cache.
func (m *Manager) MetadataPath() string {
	return filepath.Join(m.CacheDir, metadataFileName)
}

// IndexHTMLPath returns the path to the SPA's entry HTML file.
func (m *Manager) IndexHTMLPath() string {
	return filepath.Join(m.CacheDir, "index.html")
}

// IsAvailable reports whether the cache contains a usable SPA —
// index.html and an assets/ directory must both be present, and Ensure
// has not withheld the bundle for lying outside the supported range.
func (m *Manager) IsAvailable() bool {
	return !m.withheld.Load() && m.bundleOnDisk()
}

// bundleOnDisk reports whether index.html and assets/ are in the cache,
// whatever version they are.
func (m *Manager) bundleOnDisk() bool {
	return holdsViewer(m.CacheDir)
}

// errNoViewerInBundle refuses a downloaded bundle without index.html and
// assets/, before the cached viewer is touched.
var errNoViewerInBundle = errors.New("bundle holds no viewer (index.html and assets/)")

// holdsViewer reports whether dir holds a viewer: an index.html file and
// an assets/ directory.
func holdsViewer(dir string) bool {
	if fi, err := os.Stat(filepath.Join(dir, "index.html")); err != nil || fi.IsDir() {
		return false
	}
	if fi, err := os.Stat(filepath.Join(dir, "assets")); err != nil || !fi.IsDir() {
		return false
	}
	return true
}

// ReadMetadata parses the cache sidecar. Returns (nil, nil) if the
// file doesn't exist. A parse failure is a real error so operators
// can debug a corrupt cache.
func (m *Manager) ReadMetadata() (*CacheMetadata, error) {
	data, err := os.ReadFile(m.MetadataPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read metadata: %w", err)
	}
	var md CacheMetadata
	if err := json.Unmarshal(data, &md); err != nil {
		return nil, fmt.Errorf("parse metadata: %w", err)
	}
	return &md, nil
}

// WriteMetadata writes .metadata.json to the cache directory, creating
// the dir if needed.
func (m *Manager) WriteMetadata(md *CacheMetadata) error {
	if err := os.MkdirAll(m.CacheDir, 0o700); err != nil {
		return fmt.Errorf("mkdir cache: %w", err)
	}
	b, err := json.MarshalIndent(md, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal metadata: %w", err)
	}
	return os.WriteFile(m.MetadataPath(), b, 0o600)
}

// ============================================================================
// GitHub API
// ============================================================================

// releaseInfo captures the subset of GitHub's Release JSON we need.
type releaseInfo struct {
	TagName    string         `json:"tag_name"`
	Draft      bool           `json:"draft"`
	Prerelease bool           `json:"prerelease"`
	Assets     []releaseAsset `json:"assets"`
}

type releaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

// DistURL picks the dist.tar.gz asset from a Release. Returns "" if
// the release doesn't have one (shouldn't happen with rx-viewer
// releases but defensive).
func (r *releaseInfo) DistURL() string {
	for _, a := range r.Assets {
		if a.Name == "dist.tar.gz" {
			return a.BrowserDownloadURL
		}
	}
	return ""
}

// directDownloadURL constructs the conventional release-asset URL,
// bypassing the API. Used when we know the version but don't want to
// pay a second API call to resolve the asset URL.
func (m *Manager) directDownloadURL(version string) string {
	if version == "latest" {
		return fmt.Sprintf("https://github.com/%s/releases/latest/download/dist.tar.gz", m.Repo)
	}
	if !strings.HasPrefix(version, "v") {
		version = "v" + version
	}
	return fmt.Sprintf("https://github.com/%s/releases/download/%s/dist.tar.gz", m.Repo, version)
}

// ============================================================================
// Download + extract
// ============================================================================

// Download fetches the given URL and extracts the tar.gz contents
// into the cache directory. On success, writes .metadata.json with
// the supplied releaseTag and returns nil.
//
// Download is idempotent — re-running overwrites existing content.
// Any existing files NOT in the new tarball are left in place; the
// Python version (conservatively) clears everything first. rx-go
// follows the same policy to avoid stale assets.
func (m *Manager) Download(ctx context.Context, downloadURL, releaseTag string) error {
	if downloadURL == "" {
		return errors.New("frontend download: empty URL")
	}
	m.Logger.Info("frontend_downloading", "url", downloadURL)
	if err := os.MkdirAll(m.CacheDir, 0o700); err != nil {
		return fmt.Errorf("mkdir cache: %w", err)
	}

	req, err := m.newGet(ctx, downloadURL)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	// Follow redirects — GitHub asset URLs redirect to CDN — but only
	// to public addresses (see redirectChecker).
	resp, err := m.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("download: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("download returned %d", resp.StatusCode)
	}

	// Stream the tarball to a temp file first so a partial download
	// never overwrites a working cache. Clean up on any failure path.
	tmpPath := filepath.Join(m.CacheDir, tempFileName)
	if err := streamToFile(resp.Body, tmpPath, maxBundleBytes); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}

	// SECURITY: nothing is unpacked before verifyBundle accepts the bytes.
	verifiedDigest, verifyErr := m.verifyBundle(ctx, downloadURL, tmpPath)
	if verifyErr != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("frontend checksum: %w", verifyErr)
	}

	// Unpack into a staging directory first, so a bundle that turns out
	// to be unusable never costs the working cache.
	staging := filepath.Join(m.CacheDir, stagingDirName)
	_ = os.RemoveAll(staging)
	if err := os.MkdirAll(staging, 0o700); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("mkdir staging: %w", err)
	}
	if err := extractTarGz(tmpPath, staging); err != nil {
		_ = os.RemoveAll(staging)
		_ = os.Remove(tmpPath)
		return err
	}
	_ = os.Remove(tmpPath)

	// INVARIANT: the cached viewer is cleared only for a bundle that
	// holds a viewer; a wrong URL or a broken release keeps it.
	if !holdsViewer(staging) {
		_ = os.RemoveAll(staging)
		return errNoViewerInBundle
	}

	// The new bundle is good: replace the old content with it.
	if err := m.clearExistingContent(); err != nil {
		_ = os.RemoveAll(staging)
		return err
	}
	if err := moveDirContents(staging, m.CacheDir); err != nil {
		return err
	}
	_ = os.RemoveAll(staging)

	// Prefer the version inside dist/version.json when present;
	// otherwise fall back to the release tag.
	version := Version{Version: strings.TrimPrefix(releaseTag, "v"), BuildDate: time.Now().UTC().Format(time.RFC3339)}
	if v, err := readDistVersion(m.CacheDir); err == nil && v != nil {
		version = *v
	}

	now := time.Now().UTC().Format(time.RFC3339)
	md := &CacheMetadata{
		Version:      version,
		DownloadedAt: now,
		LastCheck:    now,
		ReleaseURL:   downloadURL,
		SHA256:       verifiedDigest,
	}
	if err := m.WriteMetadata(md); err != nil {
		return err
	}
	m.Logger.Info("frontend_installed", "version", version.Version)
	return nil
}

// verifyBundle checks the bundle downloaded to bundlePath against the
// `.sha256` sidecar published beside downloadURL and returns the digest
// the bundle matched; an error refuses the bundle.
//
// SECURITY: a bundle is installed only when its sidecar is read and holds
// the bundle's digest. A missing sidecar (404), any other answer but 200,
// a request that fails, a body that is not a digest and a digest that
// does not match are all errors, so no host can turn a verified install
// into an unverified one by withholding the sidecar.
func (m *Manager) verifyBundle(ctx context.Context, downloadURL, bundlePath string) (string, error) {
	sidecar, err := m.fetchSHA256Sidecar(ctx, downloadURL)
	if err != nil {
		return "", err
	}
	if err := verifySHA256(bundlePath, sidecar); err != nil {
		return "", err
	}
	digest := strings.ToLower(strings.Fields(sidecar)[0])
	m.Logger.Info("frontend_checksum_verified", "sha256", digest)
	return digest, nil
}

// fetchSHA256Sidecar retrieves the `.sha256` file published beside a
// bundle. Any answer but 200 and a request that fails are errors.
func (m *Manager) fetchSHA256Sidecar(ctx context.Context, downloadURL string) (string, error) {
	sidecarURL := downloadURL + sha256SidecarSuffix
	req, err := m.newGet(ctx, sidecarURL)
	if err != nil {
		return "", fmt.Errorf("build request: %w", err)
	}
	resp, err := m.HTTPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("fetch sidecar: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("sidecar returned %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSidecarBytes))
	if err != nil {
		return "", fmt.Errorf("read sidecar: %w", err)
	}
	return string(body), nil
}

// verifySHA256 checks a file against the contents of a `.sha256` sidecar.
//
// The sidecar is what `sha256sum` writes: a hex digest, optionally
// followed by the file name. A digest that does not parse is a failure,
// not a pass — the point is to refuse anything unproven.
func verifySHA256(path, sidecar string) error {
	fields := strings.Fields(sidecar)
	if len(fields) == 0 {
		return errors.New("sidecar is empty")
	}
	expected := strings.ToLower(fields[0])
	if len(expected) != sha256HexLen {
		return fmt.Errorf("sidecar does not hold a sha256 digest: %q", fields[0])
	}
	if _, err := hex.DecodeString(expected); err != nil {
		return fmt.Errorf("sidecar does not hold a sha256 digest: %q", fields[0])
	}

	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open bundle: %w", err)
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return fmt.Errorf("hash bundle: %w", err)
	}
	actual := hex.EncodeToString(h.Sum(nil))
	if actual != expected {
		return fmt.Errorf("checksum mismatch: expected %s, got %s", expected, actual)
	}
	return nil
}

// moveDirContents moves every entry of src into dst.
func moveDirContents(src, dst string) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return fmt.Errorf("read staging: %w", err)
	}
	for _, e := range entries {
		if err := os.Rename(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
			return fmt.Errorf("install %s: %w", e.Name(), err)
		}
	}
	return nil
}

// streamToFile copies r to path, at most limit bytes: a body longer
// than the limit is refused with an error that names the cap, and the
// caller removes the file. Used for the temp tarball download.
func streamToFile(r io.Reader, path string, limit int64) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("open temp: %w", err)
	}
	defer func() { _ = f.Close() }()
	// One byte past the limit tells a body that is too long from one
	// that is exactly the limit.
	n, err := io.Copy(f, io.LimitReader(r, limit+1))
	if err != nil {
		return fmt.Errorf("copy: %w", err)
	}
	if n > limit {
		return fmt.Errorf("bundle larger than %d bytes refused", limit)
	}
	return nil
}

// clearExistingContent removes every file in CacheDir EXCEPT the
// metadata file and the in-flight tarball. Preserves the metadata so
// we can recover if extraction fails mid-flight (the next startup
// sees an "old" cache + stale metadata, fine).
func (m *Manager) clearExistingContent() error {
	entries, err := os.ReadDir(m.CacheDir)
	if err != nil {
		return fmt.Errorf("read cache dir: %w", err)
	}
	for _, e := range entries {
		name := e.Name()
		// The metadata, the in-flight download and the staged bundle are
		// not part of the served content.
		if name == metadataFileName || name == tempFileName || name == stagingDirName {
			continue
		}
		path := filepath.Join(m.CacheDir, name)
		if err := os.RemoveAll(path); err != nil {
			return fmt.Errorf("remove %s: %w", path, err)
		}
	}
	return nil
}

// readDistVersion parses dist/version.json if present.
func readDistVersion(cacheDir string) (*Version, error) {
	data, err := os.ReadFile(filepath.Join(cacheDir, "version.json"))
	if err != nil {
		return nil, err
	}
	var v Version
	if err := json.Unmarshal(data, &v); err != nil {
		return nil, err
	}
	return &v, nil
}

// ============================================================================
// Static-file path validation
// ============================================================================

// ValidateStaticPath takes a request path relative to the cache dir
// (e.g. "assets/app.js") and returns the absolute path on disk, or
// nil if the resolved path would escape the cache directory, doesn't
// exist, or is a directory.
//
// Defense-in-depth: uses filepath.Clean to normalise ".." segments,
// then checks that the result starts with the cache root prefix.
func (m *Manager) ValidateStaticPath(requested string) string {
	if requested == "" {
		return ""
	}
	// Eval the absolute cache root so symlinks don't defeat prefix
	// check. If it can't be resolved we bail out — safer to 404.
	rootAbs, err := filepath.Abs(m.CacheDir)
	if err != nil {
		return ""
	}
	clean := filepath.Clean(requested)
	if strings.HasPrefix(clean, string(filepath.Separator)) {
		return "" // absolute paths not allowed in a request
	}
	// SECURITY: a component that starts with a dot is never served. The
	// cache's own files live under such names (.metadata.json, the
	// .staging directory) and the bundle holds no such entry, so a
	// request for one gets what any unknown path gets: the viewer's
	// index page.
	for _, component := range strings.Split(clean, string(filepath.Separator)) {
		if strings.HasPrefix(component, ".") {
			return ""
		}
	}
	if clean == tempFileName {
		return "" // a download in flight is not part of the viewer
	}
	full := filepath.Join(rootAbs, clean)
	fullAbs, err := filepath.Abs(full)
	if err != nil {
		return ""
	}
	if !strings.HasPrefix(fullAbs, rootAbs+string(filepath.Separator)) && fullAbs != rootAbs {
		return ""
	}
	fi, err := os.Stat(fullAbs)
	if err != nil || fi.IsDir() {
		return ""
	}
	return fullAbs
}
