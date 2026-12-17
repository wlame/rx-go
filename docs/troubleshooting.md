# Troubleshooting

Common problems and how to resolve them.

## `Ripgrep (rg) is not installed or not on PATH`

### Symptom

```text
Error: Ripgrep (rg) is not installed or not on PATH
```

Exit code 1 on any `rx trace` call with a pattern and on
`rx logs trace`; `503 Service Unavailable` on `/v1/trace` and
`/v1/logs/trace`. `rx trace --signatures PATH` without a pattern runs
no `ripgrep` and keeps working. `rx samples` and `/v1/samples` do not
use `ripgrep` and keep working.

### Cause

`rx` delegates regex matching to `ripgrep`. The `rg` executable must
be reachable via `$PATH`.

### Fix

Install `ripgrep`:

```bash
# Linux (debian/ubuntu)
sudo apt install ripgrep

# Linux (rhel/fedora)
sudo dnf install ripgrep

# macOS
brew install ripgrep

# Verify
rg --version
```

On `rx serve`, check:

```bash
curl -s http://127.0.0.1:7777/health | jq '.ripgrep_available'
# Should be true.
```

If `rg` is installed but `rx` doesn't see it, the PATH at server
startup time didn't include `rg`'s location. Restart `rx serve` with
an explicit `PATH=/usr/local/bin:/usr/bin:... rx serve`.

## `path is outside all search roots`

### Symptom

```text
Access denied: path '/etc/passwd' is outside all search roots: '/var/log'
```

Exit code 4 on CLI; `403 path_outside_search_root` on HTTP.

### Cause

The requested path doesn't resolve into any configured
`--search-root`.

### Fix

Either:

- Add the relevant directory with `--search-root=/path`
- Move your test file into an already-allowed directory
- For CLI use, clear the sandbox by not setting `RX_SEARCH_ROOTS`

For CLI use outside `rx serve`, the sandbox is typically unset — if
you're hitting this error on the CLI, someone set `RX_SEARCH_ROOTS`
globally. Check:

```bash
env | grep RX_SEARCH_ROOTS
```

Unset it (`unset RX_SEARCH_ROOTS`) if you want an unsandboxed CLI run.

## Cache directory permission denied

### Symptom

`rx index` or a `POST /v1/index` task fails before it reads the file:

```text
Error: /var/log/app.log: cannot store the line index: write in the index cache directory /home/you/.cache/rx/indexes: open /home/you/.cache/rx/indexes/.tmp-probe-123: permission denied
```

`rx samples`, `GET /v1/samples` and `rx trace` still answer, but log one
warning per process and keep nothing:

```text
WARN index_not_stored dir=/home/you/.cache/rx/indexes error="cannot store the line index: ..."
WARN trace_cache_write_failed path=/var/log/app.log error="SaveCache: mkdir ...: not a directory"
```

A lookup in a compressed file then reads the file up to the line asked
for on every call, which is slow for a line near the end.

### Cause

The cache directory isn't writable by the running user, or
`RX_CACHE_DIR` names a regular file rather than a directory (the
message then ends in `not a directory`).

### Fix

Check ownership:

```bash
ls -la ~/.cache/rx
# Should be owned by the running user.
```

If running `rx` under a service account without a writable `$HOME`,
set `RX_CACHE_DIR`:

```bash
sudo -u rxuser env RX_CACHE_DIR=/var/cache/rx rx serve
```

Ensure the directory exists and is writable:

```bash
sudo mkdir -p /var/cache/rx
sudo chown rxuser:rxuser /var/cache/rx
```

## Frontend SPA not loading

### Symptom

Browsing to `http://127.0.0.1:7777/` shows a redirect to `/docs`
(Swagger UI) instead of the `rx-viewer` SPA.

### Cause

The SPA download failed or was skipped:

- Network firewalled from GitHub
- Rate limited on first fetch
- `--skip-frontend` was passed and no viewer is in the cache
- `RX_FRONTEND_URL` or `RX_FRONTEND_VERSION` points at a bad source
- The bundle's `.sha256` sidecar did not match, or could not be read:
  the warning ends in `frontend checksum: …`
  (see [Viewer bundle integrity](concepts/security.md#the-bundle-is-verified-before-it-is-unpacked))
- No published `rx-viewer` release lies inside the range this `rx`
  supports, or the cached viewer lies outside it and could not be
  replaced

### Fix

Check the startup output. The banner names the viewer served and why,
and `rx serve` prints one warning when a download or a check fails:

```text
Warning: viewer update check: github returned 500. Viewer: none (/ redirects to /docs).
Viewer: none (/ redirects to /docs)
```

Either:

- Connect the host to GitHub and restart
- Pre-populate `~/.cache/rx/frontend/` from another machine:
  `scp -r machineA:~/.cache/rx/frontend ~/.cache/rx/`
- Set `RX_FRONTEND_URL` to a mirror you control, with the release's
  `dist.tar.gz.sha256` beside the bundle: without the sidecar the
  bundle is refused
- Live with Swagger UI at `/docs` — all API functionality works
  without the SPA

## Webhook not firing

### Symptom

A configured webhook URL receives no calls. rx calls it with `GET`
and the payload in the query string, so a target that only accepts
`POST` answers `405`, which rx logs as `hook_failed`.

### Cause 1: SSRF rejection

The URL is in a blocked address range. A `hook_on_*` query parameter
is refused with `400` and the body names the reason; an
`RX_HOOK_ON_*_URL` stops `rx serve` from starting:

```text
invalid hook URL: http://10.0.0.5/webhook (points at a private-network address — set RX_ALLOW_INTERNAL_HOOKS=true to allow)
```

### Fix

Either:

- Use a public-IP URL
- Set `RX_ALLOW_INTERNAL_HOOKS=true` (bypasses SSRF guards — use
  carefully)

See [api/webhooks](api/webhooks.md) for the full address-range
policy.

### Cause 2: `on_match` without `max_results`

If `hook_on_match` is set but `max_results` isn't, the request
returns `400`:

```text
max_results is required when hook_on_match is configured.
```

### Fix

Add `max_results` (query param) or `--max-results` (CLI flag).

### Cause 3: Queue drops under load

The webhook dispatcher has a 512-event queue. If your endpoint is
slow, events can be dropped.

Check:

```promql
rate(rx_hook_calls_total{status="dropped"}[5m])
```

### Fix

Make the webhook endpoint faster — accept the payload asynchronously
and respond `202` immediately.

## Index not being used

### Symptom

`rx samples --lines=1000000` is slow even after `rx index` has been
run on the file.

### Cause

- The source file's mtime changed since the index was built
- The index is being consumed but the target line is far from the
  nearest checkpoint
- `--no-index` was passed on the command line

### Diagnosis

Check cache validity:

```bash
rx index /var/log/huge.log --info
```

If it prints `Error: No index found for /var/log/huge.log` and exits
3, rebuild. `--info` shows only an index that still describes the
file, so an index built before the file changed gives this error too:

```bash
rx index /var/log/huge.log --force
```

Verify by re-running with an explicit fresh invocation:

```bash
rx samples /var/log/huge.log --lines=1000000 --context=3
```

## OOM killer on large multi-pattern scans

### Symptom

`rx` is killed by the Linux OOM killer or reports allocation
failures on scans with multiple complex patterns.

### Cause

Each worker holds a copy of the compiled regex set. With 5 complex
patterns and 8 workers, peak RSS can reach several GB.

### Fix

- Reduce `RX_WORKERS`: fewer parallel automatons
- Split into multiple invocations (one pattern at a time)
- Use `--max-results` to cap result memory

See [performance#memory-profile](performance.md#memory-profile).

## Below-threshold files skipped by `rx index`

### Symptom

```bash
rx index /tmp/small.log
```

Output:

```text
No files indexed.
Skipped 1 files:
  /tmp/small.log: file size 3712 bytes is below threshold 52428800 bytes
```

### Cause

Default threshold is 50 MB. Smaller files are intentionally skipped.

### Fix

Lower the threshold per-invocation:

```bash
rx index /tmp/small.log --threshold=1
```

`--threshold=0` indexes every file whatever its size. Leaving the flag
off is how you ask for the `RX_LARGE_FILE_MB` default.

Or globally:

```bash
RX_LARGE_FILE_MB=1 rx index /tmp/small.log
```

## Server startup fails with bind error

### Symptom

```text
listen tcp 127.0.0.1:7777: bind: address already in use
```

### Cause

Another process (or another `rx serve`) is already using port 7777.

### Fix

```bash
# Find the holder.
ss -tlnp | grep 7777

# Or pick a different port.
rx serve --port=8080
```

## Request seems to hang

### Symptom

`curl http://127.0.0.1:7777/v1/trace?...` never returns.

### Cause

Long-running scan. The request runs to completion; there's no
server-side timeout.

### Diagnosis

Check the server log for this request's `request_id`:

```bash
curl -sG http://127.0.0.1:7777/v1/trace ... | jq '.request_id'
# Cross-reference with server logs.
```

Or inspect active workers:

```bash
curl -s http://127.0.0.1:7777/metrics | grep rx_active_workers
```

### Fix

For future requests:

- Add `max_results` to cap output
- Narrow the file set (`--path=<specific-file>` instead of directory)
- Build indexes so line-number resolution doesn't dominate
- Use `rx trace` with simpler patterns on a first pass

## `--force` not rebuilding an index

### Symptom

`rx index /path --force` prints only its `Indexed N files in Xs` line,
without the `path: N lines, SIZE` line it prints for each index it
builds, or completes suspiciously fast.

### Cause

This shouldn't happen — `--force` explicitly bypasses the cache-check
step. If it does:

- Make sure you're running the intended `rx` binary (`which rx`)
- `rx index /path --force --json` gives the stored file as
  `index_path`. Check its mtime.

### Fix

Delete the cache file manually:

```bash
rx index /path --delete
rx index /path
```

## Swagger UI shows no endpoints

### Symptom

`/docs` renders but shows zero endpoints or generic text.

### Cause

The OpenAPI JSON isn't loading. Usually a reverse proxy stripping
`/openapi.json` or a browser-side network error.

The page loads Swagger UI itself, its script and its stylesheet, from
`unpkg.com` (the `swagger-ui-dist` package). A browser that cannot
reach `unpkg.com` shows a blank page at `/docs`.

### Diagnosis

```bash
curl -s -o /dev/null -w '%{http_code} %{content_type}\n' http://127.0.0.1:7777/openapi.json
# Expect: 200 application/openapi+json
```

Open browser DevTools → Network tab → reload `/docs`. Check the
request to `openapi.json`.

### Fix

- If behind a proxy: ensure `/openapi.json` and `/openapi.yaml` both
  proxy through unchanged
- If the request is going to a different origin: set a `Host`
  rewrite or configure Swagger UI with the right `spec-url` (this
  requires modifying the embedded UI, not trivial)
- If `/docs` stays blank: let the browser reach `unpkg.com`. The API
  and `/openapi.json` work without the page

## CGO errors on older Linux distros

### Symptom

```text
./rx: error while loading shared libraries: GLIBC_X.XX not found
```

### Cause

You grabbed a dynamically-linked binary built for a newer glibc than
your host provides. The official static build shouldn't hit this.

### Fix

Use the static binary:

```bash
file rx
# Expect: statically linked
```

Or build from source on the target host:

```bash
CGO_ENABLED=0 go build -ldflags='-s -w' -o rx ./cmd/rx
```

## A signature of yours does not run

### Symptom

```text
Error: --signatures=broken: signature broken was not loaded; /home/you/.config/rx/signatures/bad.yml:6: broken: regex: error parsing regexp: missing closing ): `(unclosed`
```

Exit code 2 from `rx --signatures=…` (`400` from the HTTP routes), the
signature missing from `rx signatures`, or a `signature_load_error`
warning in the `rx serve` log at start.

### Cause

A signature file with a YAML error, an unknown top-level key or a value
past a limit is refused whole; a signature with a bad regex, an unknown
field, an unknown group, a duplicate id or a failing example is refused
alone. `rx serve` reads the signature files only when it starts. See
[Signatures](concepts/signatures.md#errors).

### Fix

```bash
rx signatures check ~/.config/rx/signatures/
```

```text
/home/you/.config/rx/signatures/bad.yml:6: broken: error: regex: error parsing regexp: missing closing ): `(unclosed`
examples: checked
2 files, 3 signatures, 0 rules: 1 error, 0 warnings
Error: The signature files have 1 error
```

It exits 1 while an error is left. Fix each one at its file and line,
then restart `rx serve`. `rx signatures` prints the search path and
the number of files it found there just before its last two lines,
which say whether secrets are masked and whether times are read, in
case the files are not where rx looks
([where rx finds signature files](concepts/signatures.md#where-rx-finds-signature-files)).

## Findings have no time, or four signatures did not run

### Symptom

Every finding of `rx --signatures app.log --json` has
`"time_ms": null`, the human output prints no time after a finding's
place, and `log-burst`, `time-gap`, `time-backwards` and
`unprefixed-run` are missing from the answer's `signatures`.
`rx scan app.log` reports the file `partial`:

```text
  app.log: partial, 3 findings (error-line 2, python-traceback 1)
```

A file `rx serve` scanned shows its findings without times in a
terminal run without `--time`, and a file scanned from a terminal
without `--time` shows `partial` in the viewer, with those four under
`missing`.

### Cause

`rx trace` and `rx scan` read a log's timestamps only when the run asks
for times. Without them no finding gets a time, and the default set
leaves out the signatures whose measure needs every line's time
(`rx signatures` marks them `needs --time`). `rx serve` always reads
times. rx-go v0.9.1 and older read them in every run. See
[Times on request](concepts/signatures.md#times-on-request).

### Fix

Ask for times with the flag, or set `RX_TIME` for every run:

```bash
rx --signatures --time app.log
rx scan app.log --time
export RX_TIME=1
```

The run scans only the signatures the file lacks and reads the times of
the cached findings around them, without scanning the file again for
the others. `rx signatures` ends with a `Times:` line that says whether
`RX_TIME` is on. A log chain is never scanned for signatures; for the
times of its matches, `rx logs trace --time` gives each match the time
of its line across the parts of the chain.

## A rule says its condition is a list in YAML

### Symptom

```text
$ rx signatures check
/home/you/.config/rx/signatures/team.yml:5: oom-then-disk: error: condition is a list in YAML: put it in quotes, or write SEQUENCE(...)
examples: checked
1 file, 0 signatures, 0 rules: 1 error, 0 warnings
Error: The signature files have 1 error
```

and the rule does not run:

```text
$ rx --rule=oom-then-disk logs/app.log
Error: --rule=oom-then-disk: rule oom-then-disk was not loaded; /home/you/.config/rx/signatures/team.yml:5: oom-then-disk: condition is a list in YAML: put it in quotes, or write SEQUENCE(...)
```

A condition in braces gives `condition is a mapping in YAML: put it in
quotes, or write WITHIN(...)`. One that starts with `!` or `&` loses its
first word (`condition is empty`, `condition must be text`) or refuses
the whole file with a `YAML syntax error`.

### Cause

The condition is written without quotes:

```yaml
    condition: [out-of-memory, ..1h, disk-full]
```

YAML reads `[...]` as a list and `{...}` as a mapping before rx sees
the text, and `!`, `&` and `|` at the start of a plain value are YAML
syntax too.

### Fix

Quote the condition, or write it with words and round brackets, which
need no quotes:

```yaml
    condition: '[out-of-memory, ..1h, disk-full]'
    condition: SEQUENCE(out-of-memory, ..1h, disk-full)
```

See [Rules: quoting](concepts/rules.md#quoting).

## `--rule` became three flags: `1h is a distance: was the condition quoted?`

### Symptom

```text
$ rx --rule={out-of-memory,disk-full,1h} logs/app.log
Error: --rule=1h: 1h is a distance: was the condition quoted?
```

Exit code 2, before any file is read. With a line distance the message
names the number: `--rule=3: 3 is a distance: was the condition
quoted?`. In zsh an unquoted `[...]` stops the shell first:
`zsh: no matches found: --rule=[out-of-memory,..1h,disk-full]`.

### Cause

The shell rewrote the condition before rx saw it. bash and zsh expand
an unquoted `{a,b,1h}` into one word per item, so rx receives
`--rule=out-of-memory --rule=disk-full --rule=1h`: three rules, and the
last is only a distance. `[...]` is a file pattern, and `!`, `&`, `|`
and `(` are shell syntax as well.

### Fix

Put the condition in single quotes:

```bash
rx --rule='{out-of-memory, disk-full, 1h}' logs/app.log
rx --rule='[out-of-memory, ..1h, disk-full]' logs/app.log
```

## A run with `--rule` exits 8

### Symptom

```text
$ rx --rule='[python-traceback, ..1, error-line]' logs/worker.log

Rule 'SEQUENCE(python-traceback, ..1, error-line)': 0 of 1 file (1 no)
$ echo $?
8
```

(The lines that name the request, the path and the time are left out.)

### Cause

Exit code 8 is an answer, not an error: every rule was evaluated on
every file, and no file matched. A run with `--rule` asks a yes-or-no
question, so "no for every file" has its own code, where a plain search
that finds nothing exits 0.

### How to tell it from an error

- **8** means every file was evaluated: nothing is on stderr, and in
  `--json` every element of `rule_results` has `"matched": false` and
  `"error": null`. A `no` that may change because a signature reached
  `RX_FINDINGS_MAX_PER_SIGNATURE` is listed with
  `(may change: a signature reached the cap of kept findings)` and has
  `"complete": false`.
- **1** means a file could not be evaluated: a rule that compares times
  on a file without timestamps, a file whose first or last time the rule
  needs and rx cannot read, or a file whose scan failed. The rule block
  lists the file with `error: …`, its `rule_results` element has
  `error: {code, message}` (`no_timestamps`, `no_first_time`,
  `no_last_time` or `not_scanned`), and the other files are still
  evaluated. 1 wins over 0 and 8.
- **2, 3, 4** come before any file is read: a refused flag or
  condition, a path that does not exist, a path outside the search
  roots. Each prints `Error: …` on stderr.

In a script, branch on the code: 0 is yes for some file, 8 is no for
every file, anything else is a failure.

## Debug output

`rx` has no debug mode that writes files. `rx trace --debug` is still
accepted so old scripts keep working, but it does nothing and prints a
deprecation note on stderr. For a trace answer you doubt, capture
`rx trace … --json` and run the same search with `--no-cache` and
`--no-index`: the answers must be equal. `RX_LOG_LEVEL=DEBUG` makes
`rx serve` (and every command) write the records kept at that level,
such as `hook_fired` for every webhook call; `ERROR` quiets the
per-request lines of a busy server.

## Capturing logs from `rx serve`

`rx serve` writes structured logs to stderr via `slog`. Redirect:

```bash
rx serve 2>>/var/log/rx.log
```

Or under systemd:

```ini
[Service]
ExecStart=/usr/local/bin/rx serve --host=0.0.0.0 --search-root=/var/log
StandardError=journal
```

Then `journalctl -u rx` shows structured log records.

## Getting help

Still stuck?

1. Check `GET /health` for anything unexpected (`ripgrep_available: false`,
   `search_roots: null`, etc.)
2. Capture the `--json` answer, and the same run with `--no-cache --no-index`
3. File an issue at <https://github.com/wlame/rx-go/issues> with:
   - `rx --version` output
   - Exact command that reproduces
   - Full error output
   - `/health` JSON if the problem is server-side

## See also

- [Installation](installation.md)
- [Configuration](configuration.md)
- [Performance](performance.md)
- [Concepts](concepts/index.md)
