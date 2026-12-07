# Configuration

Reference for every environment variable and global flag `rx`
recognizes. A command reads the environment when it runs, so
`t.Setenv(...)` in tests and `env X=Y rx ...` in shell both work
without restarting anything. `rx serve` reads several variables only
when it starts, and a change to one of them takes a restart: among
them the settings of signature scans and findings (`RX_NO_INDEX` and
`RX_MASK_SECRETS` for the findings routes included),
`RX_MAX_SIGNATURE_SCANS`, `RX_SIGNATURES_PATH`, `RX_LOG_LEVEL`,
`RX_API_TOKEN`, `RX_TREE_REFRESH_SECONDS`, `RX_SAMPLES_WAIT_SECONDS`,
`RX_MAX_INDEX_BUILDS`, `RX_TASK_TTL_MINUTES` and the `RX_FRONTEND_*`
variables.

## Variable precedence

Configuration is resolved in this order, later items overriding
earlier ones:

1. **Compiled defaults** — the constants in source
2. **Environment variables** — read lazily on each call site
3. **Command-line flags** — supplied to the invocation

One exception: `rx samples --no-index` is combined with `RX_NO_INDEX`
rather than overriding it. Either one turns the index off, and
`--no-index=false` cannot turn the variable off.

For the cache directory:

1. `$RX_CACHE_DIR/rx`
2. `$XDG_CACHE_HOME/rx`
3. `$HOME/.cache/rx`

## Cache directory

| Variable | Default | Description |
|---|---|---|
| `RX_CACHE_DIR` | — | Base directory for `rx` caches. Appended with `rx`, so `RX_CACHE_DIR=/tmp` yields `/tmp/rx`. A relative value is taken against the directory `rx` starts in. |
| `XDG_CACHE_HOME` | — | Standard XDG variable; used when `RX_CACHE_DIR` is unset. A relative value is taken against the directory `rx` starts in. |

The resolved cache base holds:

- `indexes/` — line-offset indexes
- `trace_cache/` — trace result caches
- `findings/` — findings of signature scans, per file and signature
- `frontend/` — `rx-viewer` SPA

See [concepts/caching](concepts/caching.md).

## Chunking and workers

| Variable | Default | Description |
|---|---|---|
| `RX_WORKERS` | smaller of `NumCPU` and `RX_MAX_SUBPROCESSES` | Number of ripgrep processes a trace runs at once, and of goroutines a signature scan (`rx trace --signatures`) reads lines with (unset: the CPU count). Takes precedence when set, from 1 to 256; a larger value is used as 256. |
| `RX_MAX_SUBPROCESSES` | `20` | Most chunks one file is split into, and the worker count when `RX_WORKERS` is unset. From 1 to 256. |
| `RX_TRACE_PENDING_MB` | `64` | The most MiB of found lines (their text, and 128 bytes a line) a trace holds while they wait for the lines before them: a chunk done before an earlier chunk of its file waits for it, and a worker starts no later chunk of the file while the chunks waiting hold more. A larger value lets the workers run further ahead of the slowest one; answers are the same whatever it is. A compressed stream's lines are cut into pieces of this many MiB over twice the workers, from 256 KiB to 4 MiB of text: a stream whose decoding is refused part-way for its size keeps the matches of the pieces before the refusal, so which matches it keeps depends on this value and the worker count. A seekable file's batch of 100 frames is settled whole. From 1 to 65536. Read by `rx trace`, `rx logs trace` and `rx serve`. |
| `RX_MIN_CHUNK_SIZE_MB` | `20` | Smallest chunk the parallel scanner carves: a file is split into `size / RX_MIN_CHUNK_SIZE_MB` chunks, so a file below twice this size is scanned as one. |
| `RX_HIDDEN` | `false` | Include files and directories whose name starts with a dot. Off by default, as in `ripgrep`. The `--hidden` flag overrides it. |

See [concepts/chunking](concepts/chunking.md).

## Compressed files

| Variable | Default | Description |
|---|---|---|
| `RX_ZSTD_CHECK_BLOCKS` | `false` | Whether each zstd block is checked beyond what a plain zstd decoder checks before its text is used: the "safe" reading of a damaged zstd file. rx-go's decoder always makes these checks (a block's Huffman-coded literals, and its sizes against the frame's window), so every zstd stream, seekable frame and zstd value of a journal is read as with the variable on, whatever its value: a damaged block is refused and the file is listed as damaged. The variable is accepted, read by the boolean grammar below, and changes nothing here; a value outside the grammar is the default, with no warning. Healthy files answer the same either way. |

See [concepts/compression](concepts/compression.md).

## Long lines

| Variable | Default | Description |
|---|---|---|
| `RX_MAX_LINE_TEXT_BYTES` | `1048576` (1 MiB) | Most bytes of one line's text a trace answer holds, for a match and for a context line. A longer line is cut at the start of a character and marked `line_text_truncated`; its offset and line number stay exact. |
| `RX_MAX_SUBMATCHES_PER_LINE` | `10000` | Most submatches a trace answer lists for one line; the rest are left out and the match is marked `submatches_truncated`. |

Together they bound the memory one line costs while ripgrep's output is
read, whatever the line holds: without them a 100 MB line on which the
pattern matches every character costs about 5 GB, and one request could
exhaust a server. Both are bounded too (see
[integer settings](#integer-settings)): at most 256 MiB of text and
1,000,000 submatches per line. A trace answer that cuts a line is not written to the trace
cache. See [long lines](api/endpoints/trace.md#long-lines).

## Indexing thresholds

| Variable | Default | Description |
|---|---|---|
| `RX_LARGE_FILE_MB` | `50` | The large-file size in MB. `rx index` skips a smaller plain file unless `--threshold=N` is supplied (`--threshold=0` indexes every file; omitting the flag uses this variable). `rx samples` and `GET /v1/samples` build an index for a lookup in a plain file of this size or more, unless the lookup's lines lie in the first `RX_SAMPLES_HEAD_MB` of its text: `rx samples` then answers from that head and builds none, and `GET /v1/samples` answers from it at once and starts the build in the background. A trace answer for a plain file of this size or more is cached. The index checkpoint step is a fiftieth of it (1 MB by default). |

## Cache control

The trace cache is turned off per invocation; there is no variable to
turn it off:

- `--no-cache` on `rx trace`, `no_cache=true` on `GET /v1/trace` —
  don't consult or write the trace cache, nor the findings cache with
  `--signatures` (`signatures=`)
- `--no-index` on `rx trace`, `no_index=true` on `GET /v1/trace` —
  neither read nor write a line index; lines a capped scan left
  unnumbered are counted from the start of the file instead (same
  answer)

| Variable | Default | Description |
|---|---|---|
| `RX_TRACE_CACHE_MIN_SCAN_MS` | `10` | A complete scan that took less than this many milliseconds writes no trace-cache entry: a hit would save too little to be worth a file. A scan writes its entry only when, besides, an uncapped search would answer from it: reading its records back (about 0.25 µs a record) costs less than the scan did. A search answers from an entry only when that reading costs less than the scan it replaces: the whole recorded scan for an uncapped search, the share its cap is expected to need for a capped one (the cap among the entry's matches, and for a seekable file at least the batch of 100 frames a capped scan decodes). `0` turns the weighing off: every complete scan within `RX_TRACE_CACHE_MAX_RECORDS` writes its entry and every such entry answers. From 0 to 86400000. Read by `rx trace`, `rx logs trace` and `rx serve`. See [caching](concepts/caching.md). |
| `RX_TRACE_CACHE_MAX_RECORDS` | `2000000` | A scan with more matches writes no trace-cache entry, and a search does not read an entry holding more, whoever wrote it: the bound of an entry's size on disk (about 84 bytes a match: some 170 MB at the default) and of what a hit holds. From 0 to 1000000000. Read by `rx trace`, `rx logs trace` and `rx serve`. |
| `RX_NO_INDEX` | `false` | `rx samples`, `rx time-range`, `GET /v1/samples`, `GET /v1/time-range`, `GET /v1/findings` and the findings of `GET /v1/trace?signatures=` neither build nor read a line index; the lookup streams the file. `rx logs samples` and `GET /v1/logs/samples` read the parts of a chain that way, but the chain's description still reads the parts' stored indexes (`rx logs samples` builds one in memory for a part without one), and the index task `GET /v1/logs/samples` starts for a pending chain still builds and stores them. A samples answer is the same; the time range of a gzip, bzip2, xz or plain zstd file then has no first and last time (`source: "none"`), and the `ticks` of `GET /v1/findings` drawn over it have `start_ms` and `end_ms` `null`. `rx trace` ignores the variable, with `--signatures` too; it takes `--no-index` per call. The CLI flag is `rx samples --no-index`, which cannot turn the variable off; there is no query parameter. |

`NO_COLOR` / `RX_NO_COLOR` control color output:

| Variable | Default | Description |
|---|---|---|
| `NO_COLOR` | unset | When set to any value, disables ANSI color output (standard convention) |
| `RX_NO_COLOR` | unset | When set to any value, disables ANSI color output. Takes precedence over `NO_COLOR`. |

Both are overridden by explicit `--color=always`.

## Timestamps

`rx samples --timestamps` and `GET /v1/samples?timestamps=` find lines
by time ([timestamps](concepts/timestamps.md)), and every samples
answer gives each line its timestamp (`line_timestamps`). Two variables
say which zone a time without one is in, and a third how far a line
without one looks back for it:

| Variable | Default | Description |
|---|---|---|
| `RX_LOG_TZ` | `UTC` | The zone a file's timestamps were written in when they carry none. A query with a zone is turned into the file's wall-clock time with it, and `time_format.assumed_zone` reports it. A signature finding's `time_ms` is read in it too, so it is part of every findings cache key: a change makes every file's findings stale. |
| `RX_QUERY_TZ` | unset | The zone a time query is read in when it carries none. Unset reads such a query in the file's own frame: as the file's wall clock, or at the offset of the first timestamp of a file whose timestamps carry zones, so a time copied from a line finds that line. `local` reads it in the zone of the rx process. |
| `RX_TIMESTAMP_LOOKBACK_KB` | `64` | How far back, in KiB, a line without a timestamp of its own looks for the line whose timestamp it carries in `line_timestamps`, and a signature finding whose first line has none for its time: the nearest earlier line with one, when that line starts at most this far before it. In a ready log chain the look back continues into the parts before ([`GET /v1/logs/samples`](api/endpoints/logs-samples.md#timestamps-across-a-part-edge)). `0` gives such a line none; at most `1024`. |

## Log chains

A log chain is the files of one rotated log, read as one text
([`rx logs`](cli/logs.md)). Its parts must follow each other in time:

| Variable | Default | Description |
|---|---|---|
| `RX_CHAIN_OVERLAP_SECONDS` | `60` | How far, in seconds, the highest timestamp of a part may be after the first timestamp of the next part before the chain is invalid (reason `overlap`). It covers a program that writes to a rotated file for a moment after the rotation. From 0 to 86400; `0` allows no overlap at all. |

## Signatures

[Signatures](concepts/signatures.md) are built in, and more are read
from YAML files by the commands that use them
([`rx signatures`](cli/signatures.md)):

| Variable | Default | Description |
|---|---|---|
| `RX_SIGNATURES_PATH` | unset | Where your signature files are: directories or files separated by `:`, in order. Every `*.yml` and `*.yaml` file of a directory loads, in name order, without subdirectories or names that start with a dot; a file named here loads whatever its name; an entry that does not exist is skipped. Unset or empty: the first of `$XDG_CONFIG_HOME/rx/signatures/` and `~/.config/rx/signatures/` that exists. |
| `RX_SIGNATURES_LINE_BYTES` | `65536` | How many bytes of each line a signature scan matches against: the line without its ending, cut here. A longer line is still counted at its full length, and the scan never holds more of it. From 1024 to 1048576. |
| `RX_FINDINGS_MAX_PER_SIGNATURE` | `10000` | The most findings of one signature a scan of one file keeps: the first ones by line. The count of findings stays exact past it. From 100 to 1000000. |
| `RX_MAX_SIGNATURE_SCANS` | `1` | How many signature scans run at once in `rx serve`, `rx scan` and `rx trace --signatures`. A scan past it waits, in the order it was started, until a running scan ends; a scan whose findings are all in the [findings cache](concepts/caching.md#findings) reads no file and does not wait. From 1 to 64. |
| `RX_MASK_SECRETS` | `false` | Mask secrets in the text of findings: the signatures with `redact: true` mask what they match in excerpts, `lines`, `before`, `after`, the human output and the [findings cache](concepts/caching.md#findings) ([Masking](concepts/signatures.md#masking)). Off by default: the text of a finding is the file's text. `--mask-secrets` on `rx trace`, `rx scan` and `rx serve` overrides it, either way; for the HTTP API the mode is the one `rx serve` started with. |
| `RX_TIME` | `false` | Read the log's timestamps for the answer of `rx trace`, `rx logs trace` and `rx scan`, as `--time` does: every match of `rx trace` gets the time of its line ([The time of each match](cli/trace.md#the-time-of-each-match)), and so does every match of `rx logs trace`, across the parts of a chain ([The time of each match](cli/logs.md#the-time-of-each-match)); every finding gets its time, and the default set includes the signatures that need every line's time ([Times](cli/trace.md#times)). Off by default: no timestamp is read, a match has no `time_ms`, a finding's `time_ms` is `null`, and those signatures run only when a selection names them. `--time` on `rx trace`, `rx logs trace` and `rx scan` overrides it, either way (`--time=false`). `rx serve` always reads times. |
| `RX_FINDINGS_TEXT_MAX_BYTES` | `67108864` | The most bytes of text one answer gives for its findings: the lines of each finding, and the lines asked for around it (`rx trace --signatures -B`, `-A`, `--context`), summed over the findings in their order, each line counted with one byte more for its line break. The finding at which it runs out, and every finding after it, keep their line numbers and offsets and lose their text (`lines_truncated: true`). Each line is cut at `RX_MAX_LINE_TEXT_BYTES` as well. From 1048576 (1 MiB) to 17179869184 (16 GiB). |

## Search-root sandbox

| Variable | Default | Description |
|---|---|---|
| `RX_SEARCH_ROOTS` | — | Path-separator-delimited (`:`) list of directories. Read by every subcommand as the environment form of `--search-root`, which overrides it. With neither set, `rx serve` uses the current directory and the other subcommands have no sandbox. Exported by `rx serve` from the roots it resolved, so a child process inherits the same sandbox. |

See [concepts/security](concepts/security.md).

## Frontend cache

| Variable | Default | Description |
|---|---|---|
| `RX_FRONTEND_VERSION` | unset | Pin the `rx-viewer` SPA to a specific release tag of `wlame/rx-ui` (e.g. `v0.8.0`), with no range check and no daily check. When unset, `rx serve` installs the newest published release inside the range it supports and checks for a newer one once a day (see [`rx serve`](cli/serve.md#viewer-updates)). |
| `RX_FRONTEND_URL` | unset | Direct URL to a `dist.tar.gz` of the SPA. When set, `rx serve` downloads from this URL on every start. The host must publish the bundle's `.sha256` sidecar at the same URL plus `.sha256`, or the bundle is refused (see [Viewer bundle integrity](concepts/security.md#the-bundle-is-verified-before-it-is-unpacked)). |
| `RX_FRONTEND_PATH` | — | A directory holding a viewer build you manage, such as a local `rx-viewer` build. `rx serve` serves it as it is: no check, no download, no write, no range check, and `RX_FRONTEND_URL` and `RX_FRONTEND_VERSION` are ignored beside it. A directory without `index.html` and `assets/` serves no viewer. Tilde expansion supported. To move the cache `rx` manages, set `RX_CACHE_DIR` (see [`rx serve`](cli/serve.md#serve-a-viewer-build-you-manage)). |

## Webhooks

| Variable | Default | Description |
|---|---|---|
| `RX_HOOK_ON_FILE_URL` | — | URL fired per file after scan |
| `RX_HOOK_ON_MATCH_URL` | — | URL fired per match (requires `max_results`) |
| `RX_HOOK_ON_COMPLETE_URL` | — | URL fired once per trace |
| `RX_DISABLE_CUSTOM_HOOKS` | `false` | When truthy, per-request hook URLs (query params / flags) are silently ignored; only env-configured URLs fire. |
| `RX_ALLOW_INTERNAL_HOOKS` | `false` | When truthy, bypass the address checks of the SSRF guard: loopback, private and link-local URLs become valid. The scheme, host and credentials rules and `RX_HOOK_STRICT_IP_ONLY` still apply. |
| `RX_HOOK_STRICT_IP_ONLY` | `false` | When truthy, reject every hostname; only IP-literal URLs are allowed. Strongest defense against DNS rebinding. Independent of `RX_ALLOW_INTERNAL_HOOKS`: with both set, an internal IP literal is accepted and a hostname refused. |

See [concepts/security](concepts/security.md) and
[api/webhooks](api/webhooks.md).

## Tasks

| Variable | Default | Description |
|---|---|---|
| `RX_TASK_TTL_MINUTES` | `60` | How long finished (completed/failed) tasks stay in memory before the sweeper removes them, from 1 minute to one week (10080). At most 256 tasks are kept; past that, the oldest finished ones go first. |
| `RX_SAMPLES_WAIT_SECONDS` | `5` | How long a `GET /v1/samples` request that sends `Prefer: respond-async` waits for the line index it needs to be built (a background `index` task, one per file) before it answers `202` with the task instead of the lines; a request without the header waits for the build. A request the head of the file answers (`RX_SAMPLES_HEAD_MB`) does not wait. [`GET /v1/logs/samples`](api/endpoints/logs-samples.md) waits as long, in all, for a pending chain's index task and for a part's build. From 0 to 3600; `0` answers `202` at once whenever a build is needed. `rx samples` ignores it and waits for the build. See [`GET /v1/samples`](api/endpoints/samples.md#response-202-accepted). |
| `RX_SAMPLES_HEAD_MB` | `64` | How many MiB of a file's text, from its first byte, a samples lookup may read to answer without a line index when the file wants one (any compressed file, a plain file of `RX_LARGE_FILE_MB` or more) and has none. A request whose lines all lie in that head (positive line numbers and ranges, offsets below it, a time whose line and context lie in it) is answered at once, with the same answer the index would give: `GET /v1/samples` then starts the index build in the background and names its task in `index_build`, and `rx samples` builds no index. A position counted back from the end (`-1`), anything past the head, a time range open to the end and a time of day without a date build the index first as before. The head is the decompressed text for a compressed file. From 0 to 4096; `0` never answers early. See [line indexes](concepts/line-indexes.md#the-first-lookup-of-a-large-file). |
| `RX_MAX_INDEX_BUILDS` | `2` | How many line-index builds that `GET /v1/samples` and the index tasks of log chains ([`POST /v1/logs/index`](api/endpoints/logs-index.md), and the task `GET /v1/logs/chain` starts) start run at once in `rx serve`; a chain's task submits at most this many of its parts at a time, and the part builds of all chains together, queued or running, take at most 128 places: half the queue, so lookups always find room; at most 128 chains' index tasks run or wait at once. A build past it waits in a queue, in the order it was started, as a task whose `status` stays `queued` until a running build ends; lookups name it and wait for it like a running one, and a lookup in the head of its file is still answered at once. The queue holds at most 256 builds; past that a lookup starts none, and one that needs the index reads the file without it. The index and compress tasks that [`POST /v1/index`](api/endpoints/line-index.md) and [`POST /v1/compress`](api/endpoints/compress.md) start have a queue of their own with as many slots: at most this many of them run at once, and the others stay `queued`, holding no goroutine, until a running one ends, in the order they were created; that queue has no length limit. From 1 to 64. |
| `RX_SAMPLES_MAX_LINES` | `100000` | The most lines one `GET /v1/samples` answer may hold, summed over all its samples (a line in two samples counts twice); for [`GET /v1/logs/samples`](api/endpoints/logs-samples.md), summed over every key and piece of the answer. A request whose answer would hold more is refused with `400`, naming the setting and the count reached; the lines are counted as they are read, so the refused request stops reading there. From 1000 to 10000000. `rx samples` has no limit: it runs as the user's own process. See [`GET /v1/samples`](api/endpoints/samples.md). |
| `RX_SAMPLES_MAX_BYTES` | `268435456` (256 MiB) | The most bytes of line text one `GET /v1/samples` (or `GET /v1/logs/samples`) answer may hold, summed over all its samples like `RX_SAMPLES_MAX_LINES` (line breaks not counted). Samples are whole lines and a log's line can be megabytes long, so the line count alone does not bound an answer's memory. Past it the request is refused with `400` naming this setting; a line longer than the limit is never held whole. For [`GET /v1/logs/samples`](api/endpoints/logs-samples.md#timestamps-across-a-part-edge) what is left of it after the answer's lines also bounds the text the look back of `line_timestamps` decodes to read an earlier part's last byte. From 1048576 (1 MiB) to 17179869184 (16 GiB). `rx samples` has no limit. |

## Logging

| Variable | Default | Description |
|---|---|---|
| `RX_LOG_LEVEL` | `INFO` | `DEBUG`, `INFO`, `WARN` (alias `WARNING`), or `ERROR`, in any case. The level every `rx` command logs at: under `ERROR`, `rx serve` writes no `http_request` line per request; under `DEBUG`, the records the webhook dispatcher keeps at that level (`hook_fired`, `hook_redirect_refused`) appear. `GET /health` reports it under `constants.LOG_LEVEL`. A value that is not a level is reported once (`WARN invalid_setting name=RX_LOG_LEVEL …`) and `INFO` is used. |

## HTTP server

The listening address and the search roots are flags on `rx serve`; see
[`rx serve`](cli/serve.md). `RX_API_TOKEN` is an environment variable
only, because it is a secret, and secrets stay out of flags and process
listings:

| Variable | Default | Description |
|---|---|---|
| `RX_API_TOKEN` | unset | When set, every `/v1` request must send `Authorization: Bearer <token>`; others get `401`. `/health`, `/metrics` and the docs stay open, and `/health` reports the value as `<redacted>`. See [security](concepts/security.md#opt-in-api-token). |
| `RX_TREE_REFRESH_SECONDS` | `5` | How often, in seconds, the viewer reads the loaded (expanded) folders of its files list again while its browser tab is visible, so new, deleted and grown files show without a reload. `rx serve` reads it at start and gives it to the viewer as `tree_refresh_seconds` in [`/health`](api/endpoints/health.md). From 0 to 3600; `0` turns the refresh off. `--tree-refresh` on `rx serve` wins over it. |

## Variables rx does not read

`/health` echoes every `RX_*`, `UVICORN_*` and `PROMETHEUS_*` variable
under `environment`, as it is set, whether rx reads it or not. Several
names rx-python reads do nothing in rx: `RX_MAX_FILES`,
`RX_MAX_LINE_SIZE_KB`, `RX_DEBUG`, `RX_DEBUG_DIR`, `NEWLINE_SYMBOL` and
`RX_NO_CACHE`. Setting them changes nothing, and `/health` does not list
them under `constants`.

## Global flags

Two flags are declared on the root command, so every subcommand accepts
them, before or after the subcommand name:

| Flag | Scope | Effect |
|---|---|---|
| `--hidden` | all | Include entries whose name starts with a dot; default `RX_HIDDEN` or `false` |
| `--search-root=DIR` | all | Restrict file access to `DIR` (repeatable); default `RX_SEARCH_ROOTS`, else no sandbox — except `rx serve`, which defaults to the current directory |
| `--help`, `-h` | all | Print help for the current command |
| `--version` | root | Print `rx version <version>` |

Per-subcommand flags are documented on each CLI page:

- [`rx trace`](cli/trace.md)
- [`rx index`](cli/line-index.md)
- [`rx scan`](cli/scan.md)
- [`rx samples`](cli/samples.md)
- [`rx time-range`](cli/time-range.md)
- [`rx logs`](cli/logs.md)
- [`rx compress`](cli/compress.md)
- [`rx signatures`](cli/signatures.md)
- [`rx serve`](cli/serve.md)

## Inspecting effective configuration

With a running `rx serve`:

```bash
# Every RX_* env var visible to the server; secrets show as <redacted>.
curl -s http://127.0.0.1:7777/health | jq '.environment'

# Current effective constants.
curl -s http://127.0.0.1:7777/health | jq '.constants'

# Effective hook configuration.
curl -s http://127.0.0.1:7777/health | jq '.hooks'

# Configured search roots.
curl -s http://127.0.0.1:7777/health | jq '.search_roots'
```

## Boolean parsing

This is the grammar of the environment variables. Boolean query
parameters of the HTTP API read the same words, plus `t` and `f`, and
answer `422` for any other word where a variable keeps its default: see
[query parameter conventions](api/conventions.md#query-parameter-conventions).

Every boolean variable (`RX_HIDDEN`, `RX_NO_INDEX`, `RX_MASK_SECRETS`,
`RX_TIME`, `RX_ALLOW_INTERNAL_HOOKS`, `RX_HOOK_STRICT_IP_ONLY`,
`RX_DISABLE_CUSTOM_HOOKS`, `RX_ZSTD_CHECK_BLOCKS`) follows one rule. These values are true:

```text
true, yes, 1, on
```

These are false:

```text
false, no, 0, off
```

The comparison ignores case. Anything else, an empty value included,
leaves the variable at its default, which is `false` for every one of
them.

The webhook variables are read once, when `rx serve` starts (before it
binds) or when a trace starts, together with the `RX_HOOK_ON_*_URL`
hooks: the policy a request's hook URL is checked against is the one
its call is dialed under, and the one `/health` reports.

## Integer settings

Every integer variable accepts a whole decimal number in a fixed
range:

| Variable | Default | Minimum | Maximum | Unit |
|---|---|---|---|---|
| `RX_WORKERS` | unset | 1 | 256 | ripgrep processes, signature scan goroutines |
| `RX_MAX_SUBPROCESSES` | 20 | 1 | 256 | chunks per file, processes |
| `RX_MIN_CHUNK_SIZE_MB` | 20 | 1 | 1048576 | MB (up to 1 TiB) |
| `RX_LARGE_FILE_MB` | 50 | 1 | 1048576 | MB (up to 1 TiB) |
| `RX_MAX_LINE_TEXT_BYTES` | 1048576 | 1 | 268435456 | bytes (1 MiB to 256 MiB) |
| `RX_MAX_SUBMATCHES_PER_LINE` | 10000 | 1 | 1000000 | submatches |
| `RX_TASK_TTL_MINUTES` | 60 | 1 | 10080 | minutes (up to one week) |
| `RX_SAMPLES_WAIT_SECONDS` | 5 | 0 | 3600 | seconds |
| `RX_TIMESTAMP_LOOKBACK_KB` | 64 | 0 | 1024 | KiB |
| `RX_SAMPLES_MAX_LINES` | 100000 | 1000 | 10000000 | lines |
| `RX_SAMPLES_MAX_BYTES` | 268435456 | 1048576 | 17179869184 | bytes (1 MiB to 16 GiB) |
| `RX_SAMPLES_HEAD_MB` | 64 | 0 | 4096 | MiB of text |
| `RX_MAX_INDEX_BUILDS` | 2 | 1 | 64 | index builds running at once, and index and compress tasks running at once |
| `RX_CHAIN_OVERLAP_SECONDS` | 60 | 0 | 86400 | seconds |
| `RX_SIGNATURES_LINE_BYTES` | 65536 | 1024 | 1048576 | bytes of each line a signature scan matches |
| `RX_FINDINGS_MAX_PER_SIGNATURE` | 10000 | 100 | 1000000 | findings kept per signature and file |
| `RX_MAX_SIGNATURE_SCANS` | 1 | 1 | 64 | signature scans running at once |
| `RX_FINDINGS_TEXT_MAX_BYTES` | 67108864 | 1048576 | 17179869184 | bytes of findings' text in one answer (1 MiB to 16 GiB) |
| `RX_TREE_REFRESH_SECONDS` | 5 | 0 | 3600 | seconds between two reads of the viewer's files list |
| `RX_TRACE_CACHE_MIN_SCAN_MS` | 10 | 0 | 86400000 | milliseconds of a scan |
| `RX_TRACE_CACHE_MAX_RECORDS` | 2000000 | 0 | 1000000000 | matches in a trace-cache entry |
| `RX_TRACE_PENDING_MB` | 64 | 1 | 65536 | MiB of found lines waiting to settle |

One rule applies to all of them:

- Unset or empty: the default.
- Not a whole decimal number (`abc`, `1.5`, ` 2`, `2MB`), or below the
  minimum (`0` and negative numbers for every variable except
  `RX_SAMPLES_WAIT_SECONDS`, `RX_TIMESTAMP_LOOKBACK_KB`,
  `RX_SAMPLES_HEAD_MB`, `RX_CHAIN_OVERLAP_SECONDS`,
  `RX_TREE_REFRESH_SECONDS`, `RX_TRACE_CACHE_MIN_SCAN_MS` and
  `RX_TRACE_CACHE_MAX_RECORDS`, which take `0`): the default.
- Above the maximum: the maximum.

A value that is not used as it is logs one `invalid_setting` warning
per process, naming the variable, its value, the accepted range and
the value used instead:

```text
WARN invalid_setting name=RX_LARGE_FILE_MB value=0 problem="below the minimum" accepted="1 to 1048576" using=50
```

When the warning comes depends on the command:

- `rx serve` checks every integer and zone setting once as it starts,
  before it binds, and logs the warning of each bad value then, in the
  order of the tables on this page. A request that reads the value later
  logs nothing more.
- Every other command reads, and checks, only the settings its answer
  needs, when it needs them, and does no other work at start: rx is run
  by scripts once per file, and a fast start matters there. So
  `RX_SAMPLES_HEAD_MB=abc rx trace -e ERROR a.log` logs nothing (trace
  never reads it), and `RX_LARGE_FILE_MB=abc rx samples a.log.gz
  --lines=1` logs nothing while a compressed file's lookup has no use
  for the size; the warning comes with the first read that uses the
  value.

The minimum of `RX_LARGE_FILE_MB` matters most: the index checkpoint
step is a fiftieth of it, and at `0` every line became a checkpoint and
every plain file counted as large. The maxima bound the work and
memory one setting can ask for: 256 ripgrep processes at once, and
sizes that stay far from overflowing when turned into bytes or a
duration.

## Zone settings

Each zone variable accepts `UTC`, an IANA zone name (`Europe/Berlin`,
`America/New_York`) or a fixed offset `±HH:MM` up to 18 hours
(`+05:30`: one sign, then two digits in each field, so `+-1:00` is
refused); `RX_QUERY_TZ` also accepts `local`. A zone name is accepted
only as the zone database spells it, letter case included (`utc` and
`europe/berlin` are refused on every system, a case-insensitive macOS
file system included). The zone names are built into the binary, so
they work on a host without `/usr/share/zoneinfo`. `--file-tz` and
`file_tz` follow the same rule, without `local`.

| Variable | Default | Also accepts |
|---|---|---|
| `RX_LOG_TZ` | `UTC` | — |
| `RX_QUERY_TZ` | unset | `local` |

Any other value keeps the default and logs one `invalid_setting`
warning per process, as the integer settings do:

```text
WARN invalid_setting name=RX_LOG_TZ value=Europe/Berln problem="not a zone name" accepted="UTC, an IANA zone name or ±HH:MM" using=UTC
```

A daylight-saving change is not special: a zone-less time is read in
the zone's offset at that moment, and a wall time that a change skips
or repeats takes one of its readings, as Go's `time.Date` documents.

## Example environment for production

```bash
# Large-file-friendly thresholds.
export RX_LARGE_FILE_MB=100
export RX_MIN_CHUNK_SIZE_MB=50

# Dedicated cache directory.
export RX_CACHE_DIR=/var/cache/rx

# Extended task retention.
export RX_TASK_TTL_MINUTES=240

# Webhook destinations (internal).
export RX_HOOK_ON_COMPLETE_URL=https://internal.example.com/rx-log
export RX_ALLOW_INTERNAL_HOOKS=true

# Lock down per-request overrides.
export RX_DISABLE_CUSTOM_HOOKS=true

# The level /health reports; rx logs at INFO and above either way.
export RX_LOG_LEVEL=INFO

rx serve --host=0.0.0.0 --port=7777 \
    --search-root=/var/log \
    --search-root=/srv/data/logs
```

## See also

- [Performance](performance.md) — tuning advice grounded in benchmarks
- [Troubleshooting](troubleshooting.md) — what to check when config
  seems to be ignored
- [concepts/caching](concepts/caching.md) — cache paths
- [concepts/security](concepts/security.md) — security-related variables
