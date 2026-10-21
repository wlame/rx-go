package webapi

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/wlame/rx-go/internal/config"
	"github.com/wlame/rx-go/internal/hooks"
	"github.com/wlame/rx-go/internal/paths"
	"github.com/wlame/rx-go/pkg/rxtypes"
)

// healthOutput wraps the rxtypes.HealthResponse body for huma. huma
// requires the handler return type to have a Body field (or no body);
// the struct below follows that convention across the whole webapi
// package.
type healthOutput struct {
	Body rxtypes.HealthResponse
}

// registerHealthHandlers mounts GET /health.
//
// Matches rx-python/src/rx/web.py:291-331. Key differences vs Python:
//   - python_version → go_version.
//   - python_packages → go_packages (see buildGoPackages).
//   - Everything else stays on its Python name so rx-viewer's health
//     dashboard code doesn't need a branch.
func registerHealthHandlers(s *Server, api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "health",
		Method:      http.MethodGet,
		Path:        "/health",
		Summary:     "Health check and system introspection",
		Description: "Returns service status, ripgrep availability, app version, OS info, " +
			"environment variables, hook configuration, and tree_refresh_seconds: how often the viewer " +
			"reads the loaded folders of its files list again (0: never by itself).",
		Tags:      []string{"General"},
		Responses: errorResponses(api),
	}, func(_ context.Context, _ *struct{}) (*healthOutput, error) {
		return &healthOutput{Body: buildHealthResponse(s)}, nil
	})
}

// buildHealthResponse assembles the full HealthResponse struct. Factored
// out of the handler so tests can call it directly without spinning up
// a full httptest server.
func buildHealthResponse(s *Server) rxtypes.HealthResponse {
	return rxtypes.HealthResponse{
		Status:           "ok",
		RipgrepAvailable: s.cfg.RipgrepPath != "",
		AppVersion:       s.cfg.AppVersion,
		ContractVersion:  ContractVersion,
		Features:         Features(),
		GoVersion:        runtime.Version(),
		OSInfo:           getOSInfo(),
		SystemResources:  getSystemResources(),
		GoPackages:       getGoPackages(),
		Constants:        getConstants(),
		Environment:      getAppEnvVariables(),
		Hooks:            getHookConfigMap(*s.cfg.HookEnv),
		DocsURL:          "https://github.com/wlame/rx-tool",
		// NewServer filled it in (applyConfigDefaults), so it is never nil.
		TreeRefreshSeconds: *s.cfg.TreeRefreshSeconds,
		SearchRoots:        getSearchRootsForHealth(),
	}
}

// getOSInfo is the runtime.GOOS/GOARCH bundle for /health.
func getOSInfo() map[string]string {
	return map[string]string{
		"system":  runtime.GOOS,
		"machine": runtime.GOARCH,
		// release/version are Linux-specific on Python's side; Go doesn't
		// have a cross-platform way to get them without cgo. We report
		// the compiler instead, which is more useful for debugging.
		"compiler": runtime.Compiler,
		"version":  runtime.Version(),
	}
}

// getSystemResources returns a best-effort resource snapshot. Python's
// version uses psutil; Go's stdlib doesn't expose RAM totals, but on
// Linux we can parse /proc/meminfo without cgo. The same approach covers
// the common deployment target for rx-go.
//
// previously all three ram_* fields were
// hard-coded null. With /proc/meminfo parsing we now populate them on
// Linux; macOS / Windows still return null because adding platform-
// specific syscalls would require cgo or build tags and the containers
// we care about are Linux-based.
func getSystemResources() map[string]any {
	out := map[string]any{
		"cpu_cores":          runtime.NumCPU(),
		"cpu_cores_physical": runtime.NumCPU(),
		// Explicit nulls for parity with Python's schema — rx-viewer
		// displays "N/A" when a field is nil. These are overwritten
		// below when /proc/meminfo is available.
		"ram_total_gb":     nil,
		"ram_available_gb": nil,
		"ram_percent_used": nil,
	}
	if totalGB, availGB, percentUsed, ok := readMemInfoGB(); ok {
		out["ram_total_gb"] = totalGB
		out["ram_available_gb"] = availGB
		out["ram_percent_used"] = percentUsed
	}
	return out
}

// readMemInfoGB reads /proc/meminfo (Linux) and returns
// (total_gb, available_gb, percent_used, ok). Returns ok=false on any
// platform without /proc/meminfo or when the file can't be parsed, so
// the caller can fall back to null.
//
// Units: kilobytes in /proc/meminfo → gibibytes in Python's output.
// Python uses GB = 1024^3 (psutil convention) — match that here.
func readMemInfoGB() (totalGB, availGB, percentUsed float64, ok bool) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0, 0, false
	}
	var totalKB, availKB int64
	haveTotal, haveAvail := false, false
	for _, line := range strings.Split(string(data), "\n") {
		switch {
		case strings.HasPrefix(line, "MemTotal:"):
			totalKB = parseMemKB(line)
			haveTotal = totalKB > 0
		case strings.HasPrefix(line, "MemAvailable:"):
			availKB = parseMemKB(line)
			haveAvail = availKB > 0
		}
		if haveTotal && haveAvail {
			break
		}
	}
	if !haveTotal || !haveAvail {
		return 0, 0, 0, false
	}
	// Kilobytes → gibibytes. Divide by 1024*1024 to get GB.
	totalGB = float64(totalKB) / (1024 * 1024)
	availGB = float64(availKB) / (1024 * 1024)
	// Round to 1 decimal place to match Python's psutil rounding.
	totalGB = float64(int(totalGB*10)) / 10
	availGB = float64(int(availGB*10)) / 10
	if totalKB > 0 {
		percentUsed = float64(int((float64(totalKB-availKB)/float64(totalKB))*1000)) / 10
	}
	return totalGB, availGB, percentUsed, true
}

// parseMemKB extracts the integer kB value from a /proc/meminfo line
// like "MemTotal:       16384000 kB". Returns 0 on parse failure.
func parseMemKB(line string) int64 {
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return 0
	}
	v, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil {
		return 0
	}
	return v
}

// getGoPackages reports rx-go's own dependency versions via the build
// info embedded in the binary at compile time.
//
// This mirrors Python's "python_packages" field but using go-module
// metadata: the runtime/debug.BuildInfo API surfaces exactly the
// dependencies compiled into the current binary.
func getGoPackages() map[string]string {
	out := map[string]string{}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return out
	}
	// Hoist the interesting packages. rx-viewer's health dashboard
	// shows these by name, so the key list must match rx-python's
	// key_packages convention (load-bearing for tests).
	keyPackages := map[string]bool{
		"github.com/danielgtaylor/huma/v2":    true,
		"github.com/go-chi/chi/v5":            true,
		"github.com/klauspost/compress":       true,
		"github.com/prometheus/client_golang": true,
		"github.com/spf13/cobra":              true,
		"github.com/google/uuid":              true,
	}
	for _, dep := range info.Deps {
		if keyPackages[dep.Path] {
			out[dep.Path] = dep.Version
		}
	}
	return out
}

// getConstants returns the settings rx reads, under the keys rx-python
// reports them. A variable nothing reads (rx-python's RX_DEBUG,
// RX_MAX_FILES, RX_MAX_LINE_SIZE_KB and NEWLINE_SYMBOL) is left out, so
// /health never presents a tunable that does nothing as one in force.
func getConstants() map[string]any {
	return map[string]any{
		"LOG_LEVEL":         config.LogLevelInForce(),
		"MAX_SUBPROCESSES":  config.MaxSubprocesses(),
		"MIN_CHUNK_SIZE_MB": config.MinChunkSizeMB(),
		"CACHE_DIR":         config.GetCacheBase(),
	}
}

// getAppEnvVariables returns every environment variable whose name
// starts with an rx-related prefix, as it is set, whether rx reads it or
// not. It is an echo of the environment, not a list of settings in
// force; getConstants is that list.
func getAppEnvVariables() map[string]string {
	prefixes := []string{"RX_", "UVICORN_", "PROMETHEUS_"}
	out := map[string]string{}
	for _, kv := range os.Environ() {
		k, v, found := strings.Cut(kv, "=")
		if !found {
			continue
		}
		for _, p := range prefixes {
			if strings.HasPrefix(k, p) {
				out[k] = envValueForHealth(k, v)
				break
			}
		}
	}
	return out
}

// redactedEnvValue stands in for the value of a secret in /health.
const redactedEnvValue = "<redacted>"

// secretEnvNameParts are the name fragments that mark a variable as a
// credential. /health is open even when RX_API_TOKEN guards the API, so
// a secret it reports would hand the guard's key to anyone who asks.
var secretEnvNameParts = []string{"TOKEN", "SECRET", "PASSWORD", "KEY", "CREDENTIAL", "AUTH", "DSN"}

// envValueForHealth returns what /health reports for one variable:
// redactedEnvValue when the name marks it as a credential (the operator
// still sees that it is set), else the value, an http or https URL
// without its user, query and fragment (maskedURLValue).
func envValueForHealth(name, value string) string {
	for _, part := range secretEnvNameParts {
		if strings.Contains(name, part) {
			return redactedEnvValue
		}
	}
	return maskedURLValue(value)
}

// maskedURLValue returns an http or https URL without its user
// information, query and fragment, where a secret is most often carried
// (`https://hooks.example/notify?key=…`), and any other value as it is.
//
// SECURITY: /health is open even when RX_API_TOKEN guards the API. The
// scheme, host, port and path still tell the operator which target is
// configured.
func maskedURLValue(value string) string {
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return value
	}
	u.User = nil
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	u.RawFragment = ""
	return u.String()
}

// getHookConfigMap returns a JSON-friendly view of the hook environment
// the server runs with (the snapshot its trace route validates against),
// each URL without its user, query and fragment (maskedURLValue). Same
// keys as Python's get_hook_env_config().
func getHookConfigMap(env hooks.HookEnv) map[string]any {
	return map[string]any{
		"RX_HOOK_ON_FILE_URL":     maskedURLValue(env.OnFileURL),
		"RX_HOOK_ON_MATCH_URL":    maskedURLValue(env.OnMatchURL),
		"RX_HOOK_ON_COMPLETE_URL": maskedURLValue(env.OnCompleteURL),
		"RX_DISABLE_CUSTOM_HOOKS": env.DisableCustom,
		"custom_hooks_enabled":    !env.DisableCustom,
		"hooks_configured":        env.OnFileURL != "" || env.OnMatchURL != "" || env.OnCompleteURL != "",
	}
}

// getSearchRootsForHealth returns the search-roots slice (or nil when
// the sandbox is off, matching Python's null).
func getSearchRootsForHealth() []string {
	roots := paths.GetSearchRoots()
	if len(roots) == 0 {
		return nil
	}
	return roots
}
