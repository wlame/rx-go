# `rx serve`

Start the HTTP API server — exposes the full `rx` feature set over HTTP,
serves the `rx-viewer` SPA, publishes OpenAPI 3.1, and exports Prometheus
metrics.

## Synopsis

```text
rx serve [flags]
```

## Description

`rx serve` binds to a TCP port and runs an HTTP server with:

- All `/v1/*` endpoints (trace, samples, time range, index, compress, tree, tasks, log chains, signatures, findings)
- `/health` — readiness probe with system info
- `/metrics` — Prometheus exposition format
- `/docs` — Swagger UI generated from OpenAPI 3.1, served from the binary (works offline)
- `/redoc` — ReDoc alternative, served from the binary too
- `/openapi.json` and `/openapi.yaml` — raw OpenAPI spec
- `/` and `/assets/*` — static file serving for the `rx-viewer` SPA

The server accepts `SIGINT` and `SIGTERM` for graceful shutdown with a
10-second drain window for in-flight requests.

## Flags

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--host` | `string` | `127.0.0.1` | Interface to bind |
| `--port` | `int` | `7777` | TCP port to bind |
| `--search-root` | `string[]` | `RX_SEARCH_ROOTS`, else current directory | Restrict file access to this directory (repeatable) |
| `--skip-frontend` | `bool` | `false` | Don't attempt to download or check the `rx-viewer` SPA; serve what is cached |
| `--update-viewer` | `bool` | `false` | Check GitHub for a newer `rx-viewer` release inside the supported range now, instead of once a day. Exits 2 with `--skip-frontend`, and when `RX_FRONTEND_PATH` is set |
| `--mask-secrets` | `bool` | `RX_MASK_SECRETS`, else `false` | Mask what the signatures with `redact: true` match in every findings answer the server gives and in the findings cache ([Masking](../concepts/signatures.md#masking)). The mode is the server's, for every request, until it stops; the banner names it |
| `--tree-refresh` | `int` | `RX_TREE_REFRESH_SECONDS`, else `5` | How often, in seconds, the viewer reads the loaded folders of its files list again; `0` turns it off. From 0 to 3600; another value exits 2. See [The files list refresh](#the-files-list-refresh) |

### Default behavior

- **`--host=127.0.0.1`** — binds to loopback only. Use `0.0.0.0` to accept
  external connections (combine with a reverse proxy for TLS). An IPv6
  address is given bare (`--host=::1`) and shown in brackets in the
  banner (`http://[::1]:7777`); an empty `--host=` binds the loopback.
- **`--port=7777`** — arbitrary default. Any non-privileged port works.
  `--port=0` asks the system for a free port; the banner's first line
  names the port the server got (`Starting RX API server on
  http://127.0.0.1:53817`), so a script can read it from there.
- **`--search-root`** — if omitted, the roots in `RX_SEARCH_ROOTS` apply;
  without that variable, the current working directory becomes
  the only allowed root. Every file-accepting endpoint rejects paths
  outside configured roots with `403 path_outside_search_root`.
- **Secrets shown** — the text of findings (`excerpt`, `lines`,
  `before`, `after`) is the file's text unless the server starts with
  `--mask-secrets` or `RX_MASK_SECRETS=1`. A server that masks and one
  that does not can share a cache directory: each finds the other's
  entries stale and scans again, so neither gives the other's answer.
- **`--tree-refresh=5`** — the viewer reads the folders open in its
  files list again every 5 seconds (see
  [The files list refresh](#the-files-list-refresh)).

## Examples

### Minimal local server

```bash
rx serve
```

Binds `127.0.0.1:7777` with the current directory as the only search
root. Downloads the `rx-viewer` SPA from GitHub on first start (stored
under `~/.cache/rx/frontend/`) and checks for a newer release once a day
after that (see [Viewer updates](#viewer-updates)).

```text
Starting RX API server on http://127.0.0.1:7777
Search root: /home/you/projects/example
Viewer: v0.8.0 (cached)
Secrets: shown; start with --mask-secrets or RX_MASK_SECRETS=1 to mask them
Tree refresh: every 5 s
API docs available at http://127.0.0.1:7777/docs
Metrics available at http://127.0.0.1:7777/metrics
```

`Secrets:` says whether the findings answers mask secrets. Started with
`--mask-secrets` (or `RX_MASK_SECRETS=1`), the line reads
`Secrets: masked`:

```bash
rx serve --mask-secrets
```

`Tree refresh:` says how often the viewer reads its open folders again,
or `Tree refresh: off`.

With `RX_API_TOKEN` set, the banner adds
`API token: required on /v1 (RX_API_TOKEN is set)` after the
`Tree refresh:` line (see [Authentication](../api/index.md#authentication)).

### The files list refresh

```bash
rx serve --tree-refresh=30
```

With this setting the viewer reads the open folders of its files list
again every 30 seconds, so a file created, deleted or grown under the
search root shows without a reload, with its size, date and findings
and index labels. The server gives the interval to the viewer as
`tree_refresh_seconds` in [`/health`](../api/endpoints/health.md) and
does nothing else with it.

While its browser tab is visible, the viewer reads every open folder
its files list shows again every N seconds (a folder inside a closed
one is not read): one `GET /v1/tree` per folder, at most four at once,
and never a second one for a folder whose listing is still on its way.
In chain mode, a folder whose files changed also gets one
`GET /v1/logs/chains`. A round starts only after the last one has
ended. While the tab is hidden the viewer asks nothing; when the tab
is shown again, a round that fell due meanwhile runs at once. After a
round in which a listing failed, the next waits twice as long, then
twice that, up to 60 seconds (or N, when N is longer); a round that
succeeds brings the wait back to N.

The value comes from `--tree-refresh`, else `RX_TREE_REFRESH_SECONDS`,
else 5 seconds. `--tree-refresh=0` (or `RX_TREE_REFRESH_SECONDS=0`)
turns the refresh off: the viewer lists a folder when it first opens
it and when the page is reloaded; closing a folder and opening it
again shows the rows it already holds. The range is 0 to 3600: a flag outside it
exits 2, and a variable outside it is read by the rule of the
[integer settings](../configuration.md#integer-settings) (the default
below the minimum, the maximum above it, with a warning).

### Production-style bind

```bash
rx serve --host=0.0.0.0 --port=8080 \
    --search-root=/var/log \
    --search-root=/var/data/exports
```

Binds all interfaces on port 8080 with two search roots. Any request
referencing a path outside `/var/log` or `/var/data/exports` returns
`403`. For public-facing deployments, front this with Nginx, Caddy, or
an ingress controller for TLS termination and auth.

### Air-gapped / offline

```bash
rx serve --skip-frontend
```

Skips the SPA fetch. The `/` route redirects to `/docs` (Swagger UI)
when no SPA is cached, or when the cached one lies outside the range this
`rx` supports (see [Viewer updates](#viewer-updates)). Use when:

- The host is offline or firewalled from GitHub
- You've pre-populated `~/.cache/rx/frontend/` via another mechanism
- You only need the API, not the web UI

### Pinned SPA version

```bash
RX_FRONTEND_VERSION=v0.8.0 rx serve
```

Pins to a specific `rx-viewer` release, with no range check and no daily
check. Once cached, the SPA is reused until the version env var changes.
Without it, `rx` serves the newest release inside the range it supports
(see [Viewer updates](#viewer-updates)).

### Check for a newer viewer now

```bash
rx serve --update-viewer
```

Asks GitHub for a newer `rx-viewer` release inside the supported range at
this start, whatever the last check says, and installs it before the
server binds.

### Serve a viewer build you manage

```bash
RX_FRONTEND_PATH=~/src/rx-viewer/dist rx serve
```

Serves the viewer in that directory as it is — a local build of
`rx-viewer`, or a copy you keep on a host without GitHub access. The
directory belongs to you: `rx` asks GitHub nothing for it, downloads
nothing into it, writes no `.metadata.json` in it and does not create it.
There is no range check either. The banner names it:

```text
Viewer: v0.8.0-6-g03013b5 from /home/you/src/rx-viewer/dist (RX_FRONTEND_PATH, served as it is)
```

The version is the one the build's `version.json` stamps (else the one a
copied cache's `.metadata.json` records). A directory without
`index.html` and `assets/`, or one that does not exist, serves no viewer
(`/` redirects to `/docs`) and prints one warning. `RX_FRONTEND_URL` and
`RX_FRONTEND_VERSION` are ignored beside it, with a warning, and
`--update-viewer` exits 2: there is nothing to update.

To move the cache `rx` manages itself, set `RX_CACHE_DIR`; the viewer
then lives in `$RX_CACHE_DIR/rx/frontend/`.

### Webhook-emitting server

```bash
export RX_HOOK_ON_MATCH_URL=https://example.com/rx/matches
export RX_HOOK_ON_COMPLETE_URL=https://example.com/rx/complete
rx serve --search-root=/var/log
```

Every `/v1/trace` request now also fires webhooks to the configured
URLs. A request's `hook_on_*` query parameter replaces the matching
variable for that request alone, unless `RX_DISABLE_CUSTOM_HOOKS=1` is
set. See [api/webhooks](../api/webhooks.md).

## How it works

### Startup sequence

1. Apply `RX_LOG_LEVEL` to the server's logger (every `rx` command does,
   before it runs); `/health` reports the level in force
2. Check the `RX_HOOK_ON_FILE_URL`, `RX_HOOK_ON_MATCH_URL` and
   `RX_HOOK_ON_COMPLETE_URL` webhooks with the
   [SSRF guard](../concepts/security.md#webhook-ssrf-protection); abort
   with exit code 2 (`Invalid hook URL: …`) on a URL it refuses
3. Validate every `--search-root`; abort with exit code 2 on failure
4. Export `RX_SEARCH_ROOTS` to the process environment (propagates to
   any child processes like `ripgrep` — though currently unused)
5. Print a warning to stderr for a bind other machines can reach, and
   for a search root that is `/` or your home directory (see below)
6. Look up `ripgrep` on `PATH`; remember the result for `/health`
7. Best-effort install or check of the `rx-viewer` SPA (see
   [Viewer updates](#viewer-updates); 60-second budget, failure is
   non-fatal), then the banner names the viewer served and why
8. Load the [signatures](../concepts/signatures.md) once: the built-ins
   and the user's files (`RX_SIGNATURES_PATH`, or the configuration
   directory), every example checked. Each load error is logged as a
   `signature_load_error` warning with its file, line and id, and listed
   by [`GET /v1/signatures`](../api/endpoints/signatures.md); the server
   starts either way. The scan settings (`RX_WORKERS`,
   `RX_SIGNATURES_LINE_BYTES`, `RX_FINDINGS_MAX_PER_SIGNATURE`,
   `RX_TIMESTAMP_LOOKBACK_KB`, `RX_LOG_TZ`, `RX_MAX_LINE_TEXT_BYTES`,
   `RX_FINDINGS_TEXT_MAX_BYTES`, `RX_MAX_SIGNATURE_SCANS`), the
   masking mode (`--mask-secrets`, else `RX_MASK_SECRETS`) and the
   files list refresh (`--tree-refresh`, else `RX_TREE_REFRESH_SECONDS`)
   are read here too; a change to them or to a signature file takes a
   restart. The server always reads its findings' times: it has no
   `--time` flag and does not read `RX_TIME`. Its scans run the whole
   default set, the signatures that need every line's time
   (`log-burst`, `time-gap`, `time-backwards`, `unprefixed-run`)
   included, every finding carries `time_ms`, and the viewer's
   timeline places them. Every findings `cli_command` it writes
   (`GET /v1/findings`, the tasks of `POST /v1/findings`,
   `GET /v1/trace` with `signatures`) therefore ends with `--time`, so
   the command gives the same findings from a terminal. A file scanned
   from a terminal without `--time` is `partial` here until the four
   are scanned; its other findings get their times on the first read,
   without a new scan
9. Register HTTP middleware (security headers, request ID, structured
   logging, panic recovery, Prometheus metrics middleware, and last the
   `RX_API_TOKEN` Bearer check on `/v1`; see
   [Authentication](../api/index.md#authentication))
10. Register every endpoint and the static-file catch-all
11. Bind the listening socket and begin serving

If the socket bind fails (port in use, permission denied), the server
returns immediately with a non-zero exit code.

### Request flow

Each request is tagged with a UUID v7 request ID (generated if absent,
capped at 128 chars if client-supplied via `X-Request-ID`). The ID is:

- Added as an `X-Request-ID` response header
- Included in the `slog` log records for this request

When the client goes away before the answer (a browser that replaces a
request with a newer one, say), the request's work stops and the
`http_request` log line and `rx_http_responses_total` report status
`499` instead of the `500` that reached nobody; see
[metrics](../api/endpoints/metrics.md).

Webhooks carry the trace's own `request_id` (the body field), not this
ID; see [request IDs](../api/conventions.md#request-ids).

The path-sandbox check runs before any filesystem access. If the path
escapes all configured roots, the response is `403` with a structured
body:

```json
{
  "detail": "path_outside_search_root",
  "error":  "path_outside_search_root",
  "message": "path \"/etc/passwd\" is not within any configured --search-root",
  "path":   "/etc/passwd",
  "roots":  ["/var/log", "/var/data/exports"]
}
```

### Background tasks

`POST /v1/index` and `POST /v1/compress` return a task ID immediately
(status `queued`) and run the work in a detached goroutine. Poll
`GET /v1/tasks/{id}` until `status == "completed"` or `status ==
"failed"`. See [api/endpoints/tasks](../api/endpoints/tasks.md).

At most `RX_MAX_INDEX_BUILDS` (2 by default) of these tasks run at
once. A task past the limit stays `queued`, holding no goroutine, and
starts when a running one ends, in the order the tasks were created; a
queued task never starts once the server has stopped. Post four large
files with the default and two tasks read `running` while the other two
read `queued`; all four complete.

One task per path at a time, whatever the operation: while an index
task runs for a file, a second index request for it *and* a compress
request for it get `409 Conflict`, and the other way round. A compress
task holds its output path as well as its input, so a second
compression into the same output (`app.log` and `app.log.gz` both
default to `app.log.zst`) and an index request for that output are
refused too. The `409` body names the running task in `task_id`, and
its `detail` sentence names the running task's operation and the path
it holds: a compress refused because an index task runs reads
`Indexing already in progress for … (task: <the index task's ID>)`.

Finished tasks are swept from memory every 5 minutes if older than
`RX_TASK_TTL_MINUTES` (default 60). A finished index task keeps its
whole result, line index included, until then, so the table is capped
at 256 tasks: starting a task past the cap drops the oldest finished
ones, and `GET /v1/tasks/{id}` for a dropped task answers `404`.
Running and queued tasks are never dropped.

### Graceful shutdown

On `SIGINT` or `SIGTERM`, `rx serve` prints
`Received interrupt, shutting down...` (for `SIGTERM`,
`Received terminated, shutting down...`) on stderr, then:

1. The server stops accepting new connections
2. In-flight requests get up to 10 seconds to finish
3. The task manager stops its sweeper
4. The webhook dispatcher drains its queue
5. The process exits 0: a stop that was asked for and finished in time
   is a success, so a supervisor such as systemd sees a clean stop

The stop is not clean, and the process exits 5 (interrupted; see
[exit codes](index.md#exit-codes)), when the 10 seconds pass with a
request still unfinished (`Shutdown error: context deadline exceeded`
on stderr), or when a second signal arrives during the drain: the
second signal ends the process at once.

Requests not completed within 10 seconds are terminated. Set a longer
timeout by modifying the shutdown constant in source (not currently
exposed as a flag).

### Performance characteristics

- Binds one listening socket, one goroutine per connection (net/http
  default). No connection-count limit — set one via a reverse proxy
  if needed.
- Prometheus metrics are updated via atomic counters; overhead per
  request is tens of nanoseconds.
- Background task concurrency is unbounded — N simultaneous
  `POST /v1/index` calls launch N goroutines. For controlled
  parallelism, enqueue with a worker on the client side.

## Tips and gotchas

!!! warning "Default bind is loopback-only"
    `--host=127.0.0.1` is the default. If you expect external clients
    to connect and `curl localhost:7777` works but `curl <host>:7777`
    doesn't, you've hit this. Set `--host=0.0.0.0` (and put a reverse
    proxy in front if the host is internet-facing).

!!! warning "A wide bind or a wide root is announced at startup"
    `rx serve` has no authentication, so two configurations print a
    warning to stderr before the server comes up:

    - a `--host` other than a loopback address or `localhost`, such as
      `0.0.0.0` or a private address, which other machines can reach —
      the warning suggests `RX_API_TOKEN`, or, when the token is set,
      says that it crosses plain HTTP in clear text;
    - a search root that is `/` or your home directory, which serves
      every file in it except hidden ones.

    Both are allowed — a VPN or an authenticating proxy makes the first
    reasonable — but whoever reads the log sees that the choice was made.

!!! tip "Use multiple `--search-root` flags"
    Don't collapse multiple search roots into a common ancestor unless
    you mean it. `--search-root=/var --search-root=/srv` is safer than
    `--search-root=/`.

!!! warning "Search roots follow symlinks once"
    When you pass `--search-root=/path`, `rx` dereferences the symlink
    at startup to get a canonical path. Later path checks compare
    against the canonical form. This means a symlink swap after startup
    (`ln -sfn newtarget /path`) doesn't change the sandbox — restart
    the server to pick it up.

!!! warning "Frontend fetch failure is non-fatal"
    If the SPA download or the daily check fails (offline, firewall,
    rate limit, a release without `dist.tar.gz`), `rx serve` prints one
    warning and continues: with the cached viewer when there is one,
    otherwise with `/` redirecting to `/docs`. API clients are
    unaffected. `/health` still reports normally.

### Viewer updates

With no `RX_FRONTEND_URL` or `RX_FRONTEND_VERSION` set, `rx serve` serves
the newest published `rx-viewer` release inside the range this `rx` was
built against (`0.8.0 <= v < 0.10.0` today: viewer 0.8.0 is the first
that speaks contract 2, and earlier viewers are refused). Before the
server binds:

| Cache | What `rx serve` does | Banner |
|---|---|---|
| None | Reads GitHub's release list and installs the newest release inside the range | `v0.8.1 (installed)` |
| Inside the range, `last_check` under a day old | Serves it; asks GitHub nothing | `v0.8.1 (cached)` |
| Inside the range, `last_check` a day old, missing or unreadable | Reads the release list; installs a newer release inside the range, or keeps the cache; records `last_check` | `v0.8.1 (updated from v0.8.0)` or `v0.8.0 (cached)` |
| Outside the range | Counts as no cache: installs the newest release inside the range, or serves no viewer | `v0.8.1 (updated from v0.7.1)` or `none (/ redirects to /docs)` |

`--update-viewer` runs the check at once, whatever `last_check` says.
An update that replaces a cache whose `.metadata.json` records no version
says `v0.8.1 (replaced a cached viewer of unrecorded version)`.

The release list is one page of GitHub's
`/repos/wlame/rx-ui/releases`; drafts, pre-releases and tags that are
not a plain `vX.Y.Z` are skipped. When a cached viewer exists, the list
request has a 10-second limit, so an offline host starts at most that
much later. A failed check keeps the cached viewer, prints one warning
and records `last_check`, so the next try is a day later (or at the next
`--update-viewer`). A newer release past the range is logged as
`frontend_newer_release_outside_range`: upgrading `rx` brings it in.

The check runs before the listener binds, never in the background:
replacing the bundle's files under a running server could hand a browser
an `index.html` whose assets are already gone.

`RX_FRONTEND_URL` downloads its URL on every start, and
`RX_FRONTEND_VERSION` serves its pinned release; neither reads the
release list, and both leave `--update-viewer` without effect. The
banner says `(set by RX_FRONTEND_URL or RX_FRONTEND_VERSION)`.
`--skip-frontend` asks nothing and serves the cached viewer when it lies
inside the range; a cached viewer outside it is not served, and the
banner says `none (/ redirects to /docs)`. A download (from the release
list, `RX_FRONTEND_URL` or `RX_FRONTEND_VERSION`) whose bundle holds no
`index.html` and `assets/` is refused with
`bundle holds no viewer (index.html and assets/)`, and the cached viewer
stays.
`RX_FRONTEND_PATH` serves its directory as it is and wins over all of
them (see [Serve a viewer build you manage](#serve-a-viewer-build-you-manage)).

!!! note "`/metrics` includes endpoint labels, not path values"
    The Prometheus metrics label requests by **route pattern**
    (`/v1/tasks/{task_id}`), not by path value (`/v1/tasks/abc-123`),
    and a request no route matches as `unmatched`. This keeps the number
    of series fixed whatever paths clients try.

## See also

- [api/index](../api/index.md) — HTTP API overview
- [api/conventions](../api/conventions.md) — request/response envelopes, status codes
- [api/webhooks](../api/webhooks.md) — webhook config and payloads
- [concepts/security](../concepts/security.md) — sandbox, SSRF, tarball defenses
- [Configuration](../configuration.md) — every env var that affects serve
