package webapi

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"

	"github.com/wlame/rx-go/internal/cachefill"
	"github.com/wlame/rx-go/internal/config"
	"github.com/wlame/rx-go/internal/findings"
	"github.com/wlame/rx-go/internal/frontend"
	"github.com/wlame/rx-go/internal/hooks"
	"github.com/wlame/rx-go/internal/index"
	"github.com/wlame/rx-go/internal/paths"
	"github.com/wlame/rx-go/internal/prometheus"
	"github.com/wlame/rx-go/internal/samples"
	"github.com/wlame/rx-go/internal/signatures"
	"github.com/wlame/rx-go/internal/tasks"
	"github.com/wlame/rx-go/internal/trace"
)

// Config bundles the settings needed to stand up a webapi Server.
//
// All fields are optional: zero-valued / nil fields use defaults (a
// fresh trace.Engine, a default tasks.Manager, a no-op hooks firer, etc).
// This keeps tests ergonomic — httptest callers only override what they
// care about — while production callers supply fully-configured deps.
type Config struct {
	// Host/Port bind address (ListenAddress). An empty host is the
	// loopback, 127.0.0.1; port 0 asks the system for a free port, which
	// Listen reports. The CLI's --port defaults to 7777.
	Host string
	Port int

	// AppVersion surfaces through /health. Defaults to "dev".
	AppVersion string

	// RipgrepPath is empty when ripgrep is not on PATH. /health reports
	// "ripgrep_available: false" in that case, and /v1/trace returns 503
	// Service Unavailable. /v1/samples does not run ripgrep and answers
	// either way.
	RipgrepPath string

	// Backends. Any nil pointer is replaced with a sensible default at
	// NewServer() time.
	Engine      *trace.Engine
	TaskManager *tasks.Manager
	Hooks       *hooks.Dispatcher
	Frontend    *frontend.Manager

	// HookEnv is the hook environment the server runs with: the URLs of
	// RX_HOOK_ON_*_URL, RX_DISABLE_CUSTOM_HOOKS and the address policy,
	// read once by `rx serve` before it binds and used by every trace
	// request and /health answer. nil reads the environment once, at
	// NewServer.
	HookEnv *hooks.HookEnv

	// Logger used by middleware. Defaults to slog.Default().
	Logger *slog.Logger

	// APIToken, when non-empty, is required as a bearer token on every
	// /v1 request (see auth.go). Empty leaves the API open.
	APIToken string

	// ShutdownTimeout is how long Shutdown waits for in-flight requests
	// to drain before forcibly killing the server. Defaults to 10s.
	ShutdownTimeout time.Duration

	// SamplesIndexWait is how long GET /v1/samples waits for a line
	// index it needs to be built before answering 202 with the build's
	// task. Zero takes RX_SAMPLES_WAIT_SECONDS, or 5 s
	// (config.SamplesIndexWait).
	SamplesIndexWait time.Duration

	// MaxIndexBuilds is how many line-index builds that GET /v1/samples
	// and the index tasks of log chains start run at once; later ones
	// wait in a queue. The index and compress tasks of POST /v1/index and
	// POST /v1/compress have a queue of their own with as many slots
	// (clientTaskSlots). Zero takes RX_MAX_INDEX_BUILDS, or 2
	// (config.MaxIndexBuilds).
	MaxIndexBuilds int

	// Signatures is the signature catalogue the findings routes serve:
	// `rx serve` loads it once when it starts, and it never changes
	// while the server runs. Nil serves an empty catalogue (a server a
	// test builds without one).
	Signatures *signatures.Catalogue

	// Findings are the settings of the signature scans, of the findings
	// cache and of the text of findings (FindingsOptionsFromEnv), read
	// once when `rx serve` starts. Nil reads them when the server is
	// built.
	Findings *findings.TraceOptions

	// TreeRefreshSeconds is how often, in seconds, the viewer reads the
	// loaded folders of its files list again; /health gives it to the
	// viewer, and 0 turns the refresh off. `rx serve` sets it from
	// --tree-refresh or RX_TREE_REFRESH_SECONDS. Nil reads the variable
	// when the server is built (config.TreeRefreshSeconds).
	//
	// Go note: a pointer, because 0 is a value the setting accepts ("off")
	// and so cannot also mean "not set" the way a zero MaxIndexBuilds does.
	TreeRefreshSeconds *int

	// clientTaskGate, when set (tests only), is called on the worker of
	// each index or compress task of a client after the task is marked
	// running and before its work (clientTaskSlots.gate).
	clientTaskGate func(taskID string)

	// buildSamplesIndex builds and stores the index a samples lookup
	// waits for; samples.BuildIndex unless a test replaces it. Set here,
	// before the server starts, so no handler goroutine can read it
	// while it changes.
	buildSamplesIndex samplesIndexBuilder

	// findingsSummary says what the findings cache holds for a file of
	// a tree listing; findings.Summary unless a test replaces it.
	findingsSummary func(file paths.Pinned, cat *signatures.Catalogue, opts findings.ScanOptions) (*findings.FileSummary, error)

	// maxUnfinishedScans is how many findings tasks may be queued or
	// running at once; maxUnfinishedScans unless a test lowers it.
	maxUnfinishedScans int

	// scanFindings runs the scan of a findings task; findings.Scan
	// unless a test replaces it (to hold a scan while it cancels it).
	scanFindings func(ctx context.Context, file trace.SearchFile, cat *signatures.Catalogue,
		sel []*signatures.Signature, opts findings.ScanOptions) (*findings.Answer, error)

	// indexFolderFile builds the index of one file of an index task over
	// a directory; cachefill.IndexFile unless a test replaces it: to
	// cancel the task between two files, to hold one file's build while
	// the task is cancelled (the build then stops at its next read), or
	// to make a file's build fail.
	indexFolderFile func(ctx context.Context, e cachefill.Entry, s cachefill.IndexSettings,
		build *index.Progress) cachefill.FileResult
}

// Server owns the http.Server, chi router, and huma API instance.
//
// Build one via NewServer, call Start() to begin listening in a
// goroutine, and Shutdown(ctx) to drain gracefully.
type Server struct {
	cfg    Config
	router chi.Router
	api    huma.API
	http   *http.Server

	// listener is the socket Listen bound, served by Start; nil until
	// Listen runs.
	listener net.Listener

	// samplesIndex runs the index builds GET /v1/samples waits for,
	// one per file at a time.
	samplesIndex *samplesIndexBuilds

	// chainIndex runs the index task of each log chain, whose part
	// builds go through samplesIndex.
	chainIndex *chainIndexTasks

	// clientTasks runs the index and compress tasks of POST /v1/index
	// and POST /v1/compress, at most Config.MaxIndexBuilds at once.
	clientTasks *clientTaskSlots

	// scanPlaces holds one value per queued or running findings task:
	// at most Config.maxUnfinishedScans (maxUnfinishedScans) of them.
	scanPlaces chan struct{}

	// Exported for handler helpers (e.g. integration tests that need
	// to fire a direct http.Handler call).
	Handler http.Handler
}

// NewServer constructs a *Server ready to be started. It registers
// middleware and all endpoints but does NOT open a listening socket.
func NewServer(cfg Config) *Server {
	applyConfigDefaults(&cfg)

	router := chi.NewRouter()

	// ------------------------------------------------------------------
	// Middleware ordering matters for propagation.
	//   security  → response headers a meta tag cannot carry; first, so
	//               they are present on every response including a panic
	//   requestID → populates ctx, emits X-Request-ID header
	//   logger    → reads requestID from ctx; logs method/path/status
	//   recover   → converts panics to 500 + structured log
	//   metrics   → rx_http_responses_total
	//   token     → 401 for a /v1 request without the API token, after
	//               the layers above so a refusal is logged and counted
	// ------------------------------------------------------------------
	router.Use(securityHeadersMiddleware)
	router.Use(requestIDMiddleware)
	router.Use(loggingMiddleware(cfg.Logger))
	router.Use(recoverMiddleware(cfg.Logger))
	router.Use(metricsMiddleware)
	router.Use(apiTokenMiddleware(cfg.APIToken))
	// A request no route takes answers in the API's own error shape
	// under the API paths, as every error rx produces does.
	router.NotFound(apiNotFound)
	router.MethodNotAllowed(apiMethodNotAllowed(router))

	// Build the huma API with the custom OpenAPI config (title, servers,
	// info, error envelope override).
	humaCfg := newHumaConfig(cfg.AppVersion)
	api := humachi.New(router, humaCfg)

	s := &Server{
		cfg:          cfg,
		router:       router,
		api:          api,
		samplesIndex: newSamplesIndexBuilds(cfg.TaskManager, cfg.Logger, cfg.buildSamplesIndex, cfg.MaxIndexBuilds),
	}
	s.chainIndex = newChainIndexTasks(cfg.TaskManager, cfg.Logger, s.samplesIndex)
	s.clientTasks = newClientTaskSlots(cfg.TaskManager, cfg.Logger, cfg.MaxIndexBuilds)
	s.clientTasks.gate = cfg.clientTaskGate
	s.scanPlaces = make(chan struct{}, cfg.maxUnfinishedScans)

	// Schemas huma cannot reflect from the Go types; they must be in
	// place before the first operation that uses them is registered.
	registerWireSchemas(api)
	// Boolean query parameters read the RX_* words; huma captures its
	// middlewares at each Register, so this one goes first.
	api.UseMiddleware(readQueryBooleans)

	// Register all typed handlers through huma. Route order does not
	// matter across the humachi calls because chi matches exact routes
	// first; the SPA catch-all comes after.
	registerHealthHandlers(s, api)
	registerTraceHandlers(s, api)
	registerSamplesHandlers(s, api)
	registerTimeRangeHandlers(s, api)
	registerIndexHandlers(s, api)
	registerCompressHandlers(s, api)
	registerTaskHandlers(s, api)
	registerTreeHandlers(s, api)
	registerLogsHandlers(s, api)
	registerSignaturesHandlers(s, api)
	registerFindingsHandlers(s, api)
	declareOptionalBearerToken(api)
	describeQueryBooleans(api.OpenAPI())

	// Non-huma routes: /metrics (Prometheus expfmt is raw, not JSON;
	// doesn't fit huma's typed handler model), favicon, SPA.
	registerMetricsHandler(router)
	registerFaviconHandler(router)
	// SPA/static MUST be registered last so reserved prefixes fall through
	// to their registered handlers (they return 404 on miss; the SPA
	// catch-all would otherwise pretend "/v1/foo" is a client-side route).
	registerStaticHandlers(router, cfg.Frontend)

	s.http = &http.Server{
		Addr:              ListenAddress(cfg.Host, cfg.Port),
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
	}
	s.Handler = router
	return s
}

// applyConfigDefaults fills in nil/zero fields. Mutates the argument.
func applyConfigDefaults(cfg *Config) {
	if cfg.Host == "" {
		cfg.Host = DefaultHost
	}
	if cfg.AppVersion == "" {
		cfg.AppVersion = "dev"
	}
	if cfg.Engine == nil {
		cfg.Engine = trace.New()
	}
	if cfg.TaskManager == nil {
		cfg.TaskManager = tasks.New(tasks.Config{})
	}
	// Always start the sweeper, whether we built the manager or the
	// caller gave us one. Start() is idempotent (sync.Once-gated).
	cfg.TaskManager.Start()
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.HookEnv == nil {
		env := hooks.HookEnvFromEnv()
		cfg.HookEnv = &env
	}
	if cfg.ShutdownTimeout == 0 {
		cfg.ShutdownTimeout = 10 * time.Second
	}
	if cfg.SamplesIndexWait == 0 {
		cfg.SamplesIndexWait = config.SamplesIndexWait()
	}
	if cfg.MaxIndexBuilds <= 0 {
		cfg.MaxIndexBuilds = config.MaxIndexBuilds()
	}
	if cfg.buildSamplesIndex == nil {
		cfg.buildSamplesIndex = samples.BuildIndex
	}
	if cfg.findingsSummary == nil {
		cfg.findingsSummary = findings.Summary
	}
	if cfg.scanFindings == nil {
		cfg.scanFindings = findings.Scan
	}
	if cfg.indexFolderFile == nil {
		cfg.indexFolderFile = cachefill.IndexFile
	}
	if cfg.maxUnfinishedScans <= 0 {
		cfg.maxUnfinishedScans = maxUnfinishedScans
	}
	if cfg.Signatures == nil {
		// Go note: the zero Catalogue is a valid empty one: every method
		// reads nil slices and maps, and a selection of it names nothing.
		cfg.Signatures = &signatures.Catalogue{}
	}
	if cfg.Findings == nil {
		opts := FindingsOptionsFromEnv()
		cfg.Findings = &opts
	}
	if cfg.TreeRefreshSeconds == nil {
		seconds := config.TreeRefreshSeconds()
		cfg.TreeRefreshSeconds = &seconds
	}
}

// DefaultHost is the host a server binds when Config.Host is empty: the
// loopback.
const DefaultHost = "127.0.0.1"

// BindHost is the host a server binds for host: DefaultHost when it is
// empty, host itself otherwise.
func BindHost(host string) string {
	if host == "" {
		return DefaultHost
	}
	return host
}

// URLHost is the bind host of host as it is written before ":port" in an
// address or a URL: an IPv6 literal, which holds colons, in brackets
// (http://[::1]:7777), anything else as it is.
func URLHost(host string) string {
	host = BindHost(host)
	if strings.Contains(host, ":") {
		return "[" + host + "]"
	}
	return host
}

// ListenAddress is the address a server with host and port listens on:
// the bind host and the port joined as net.JoinHostPort joins them, so
// "::1" and 7777 give "[::1]:7777". Port 0 asks the system for a free
// port. A port out of range is kept as it is, and the bind refuses it.
func ListenAddress(host string, port int) string {
	return net.JoinHostPort(BindHost(host), strconv.Itoa(port))
}

// Listen binds the server's socket and returns the address it bound:
// the port the system chose when Config.Port is 0. An IPv4 address
// written as IPv4-mapped IPv6 (::ffff:127.0.0.1) is bound as the IPv4
// address, which is how net.Listen treats it. Start serves the socket.
// The error is the bind's (net.Listen's words).
func (s *Server) Listen() (net.Addr, error) {
	ln, err := net.Listen("tcp", s.http.Addr)
	if err != nil {
		return nil, err
	}
	s.listener = ln
	return ln.Addr(), nil
}

// Start serves the socket Listen bound, binding it first when Listen
// has not run. Blocks until http.Server.Serve returns (normally only on
// Shutdown or fatal error). Intended to run in its own goroutine; in
// the usual case the caller selects on SIGINT/SIGTERM and then calls
// Shutdown.
//
// It calls prometheus.Enable() before the server accepts a connection,
// so metric updates from in-flight HTTP work are recorded. CLI
// invocations (rx trace / index / samples / compress) never take this
// path, so the prometheus gate stays false for them and they pay
// nothing.
func (s *Server) Start() error {
	enableMetrics()
	if s.listener == nil {
		if _, err := s.Listen(); err != nil {
			return err
		}
	}
	err := s.http.Serve(s.listener)
	if errors.Is(err, http.ErrServerClosed) {
		// Graceful shutdown path — not an error.
		return nil
	}
	return err
}

// enableMetrics turns metric collection on and publishes the
// configuration gauges a scrape needs to read the other families.
func enableMetrics() {
	prometheus.Enable()
	prometheus.RecordConfig(config.LargeFileMB())
}

// ServeHTTP makes *Server satisfy http.Handler. Useful for httptest.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.router.ServeHTTP(w, r)
}

// Shutdown drains in-flight requests, then closes dependent backends
// (task manager, hook dispatcher). Respects the caller's ctx deadline
// as the upper bound for the drain; always runs backend shutdown even
// if the HTTP drain times out, so resources are released promptly.
func (s *Server) Shutdown(ctx context.Context) error {
	s.cfg.Logger.Info("webapi: shutdown starting")

	// The caller ctx typically already has a reasonable deadline; if
	// not, layer our own ShutdownTimeout on top.
	drainCtx, cancel := context.WithTimeout(ctx, s.cfg.ShutdownTimeout)
	defer cancel()

	// HTTP server drain first so no new work enters the backends.
	httpErr := s.http.Shutdown(drainCtx)
	// http.Server.Shutdown closes the sockets Serve is serving; a socket
	// Listen bound and Start never served is closed here. A second close
	// of a served one only returns an error, which is dropped.
	if s.listener != nil {
		_ = s.listener.Close()
	}
	if httpErr != nil {
		s.cfg.Logger.Warn("webapi: http shutdown returned error",
			slog.String("err", httpErr.Error()))
	}

	// Backends. No queued client task starts once the server has
	// stopped.
	s.clientTasks.close()
	if s.cfg.TaskManager != nil {
		s.cfg.TaskManager.Stop()
	}
	if s.cfg.Hooks != nil {
		s.cfg.Hooks.Close()
		s.cfg.Hooks.Wait()
	}
	s.cfg.Logger.Info("webapi: shutdown complete")
	return httpErr
}

// API exposes the huma.API for tests that want to enumerate registered
// operations (OpenAPI golden-file diffing uses this).
func (s *Server) API() huma.API { return s.api }

// Router exposes the underlying chi.Router for tests that need to
// install additional handlers (not used in production).
func (s *Server) Router() chi.Router { return s.router }
