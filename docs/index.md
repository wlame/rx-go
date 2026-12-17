# rx

Regex search, indexing, sampling, signature scans and seekable compression for very large text files.

`rx` is a command-line tool and HTTP API server for engineers who work with
multi-gigabyte log files, data dumps, and text corpora. It layers parallel
chunking, line-offset indexes, and seekable compression on top of `ripgrep`
so that repeated searches, line lookups, and content retrieval scale to
files in the tens of gigabytes.

!!! warning "Intended use"

    `rx` is built for **internal use on a trusted network. It is not
    intended to be exposed to the internet.**

    `rx serve` has no authentication by default: anyone who can reach the
    port can read any file under `--search-root`. Setting `RX_API_TOKEN`
    requires a bearer token on every `/v1` request (see
    [Authentication](api/index.md#authentication)), but the token is one
    shared secret and crosses plain HTTP in clear text. Bind to loopback,
    reach it over a VPN or an SSH tunnel, or front it with an
    authenticating reverse proxy. See [Security](concepts/security.md)
    for what `rx` does and does not take responsibility for.

## What makes `rx` different

- **Parallel chunking with newline-aligned boundaries.** A single file is
  split into byte ranges across a goroutine pool; each worker scans its
  range independently. No match is missed or duplicated at chunk seams.
  On a 6.3 GB log, 8 workers searched 3.18× faster than one; gains
  flatten past 4-8 workers (see
  [worker scaling](performance.md#worker-scaling)).
- **Line-offset indexes with on-disk caching.** Once built, an index maps
  line numbers to byte offsets via sparse checkpoints. Building one for
  a 6.3 GB log took 2.7 s with the file in the page cache; after that,
  line 40,000,000 comes back in 20 ms instead of 2.5 s.
- **Rotated logs read as one.** `syslog`, `syslog.1`, `syslog.2.gz`, …
  form a [log chain](concepts/log-chains.md): its parts are ordered by
  time and numbered as one text, so a line number, a time or a search
  answers as it would for the parts joined into one file, compressed
  parts and a growing active file included.
- **systemd journals as text.** `system.journal` and its archives are
  read by `rx` itself, with no `journalctl`, on every system `rx` runs
  on: each entry becomes the line `journalctl --utc -q -o
  short-iso-precise` prints, and every command works on that text. See
  [Journal files](concepts/journal-files.md).
- **Findings without writing a regex.** `rx --signatures` scans a file
  for tracebacks, crashes, secrets, SQL, bursts of lines and more with
  70 built-in [signatures](concepts/signatures.md) and your own from
  YAML, in one parallel pass, and caches the findings per file and
  signature. With `--mask-secrets`, secrets are masked in every
  finding's text. With `--time`, every finding and every match carries
  its time, and the signatures that read every line's time (bursts of
  lines, gaps, a clock going back) run in the default set too
  ([Times on request](concepts/signatures.md#times-on-request)).
- **Rules over findings.** `rx --rule='[out-of-memory, ..1h, disk-full]'`
  answers yes or no for each file: a condition over several signatures,
  with `AND`, `OR`, `NOT`, order and distance in lines, bytes or time,
  and on yes the line, offset and time of each finding it used
  ([Rules](concepts/rules.md)). The run exits 8 when no file matched.
- **Seekable zstd output.** `rx compress` writes zstd streams as
  independent frames with an appended seek table, trading a larger
  output for random-access decompression: on a 465 MB log, the default
  4 MiB frames gave 47.8 MB where one-frame `zstd -3` gave 41.6 MB (15%
  more; see [frame size trade-off](performance.md#frame-size-trade-off)).
  Later `rx samples` calls can read any line from the compressed file
  without sequentially scanning earlier bytes.

## Quick look

```bash
# Search a log; every match comes with its line number and byte offset.
rx "timeout.*ms" /var/log/app-2026-03.log

# Build a line index so future line-number lookups are instant.
rx index /var/log/app-2026-03.log

# Pull lines 450000-450010 with 3 lines of context on each side.
rx samples /var/log/app-2026-03.log --lines=450000-450010 --context=3

# Find tracebacks, secrets, SQL and more with the built-in signatures,
# each finding with its time.
rx --signatures --time /var/log/app-2026-03.log

# Which files have a full disk at most an hour after an out-of-memory error?
rx --rule='[out-of-memory, ..1h, disk-full]' /var/log/app/

# Turn the log into a seekable archive — random-access line lookups
# remain O(1).
rx compress /var/log/app-2026-03.log

# Read a rotated log (syslog, syslog.1, syslog.2.gz, …) as one file, by time.
rx logs samples /var/log/syslog --timestamps=2026-10-03T14:00..2026-10-03T14:05

# Start the HTTP API + rx-viewer SPA on port 7777.
rx serve --search-root=/var/log
```

## Where to go next

<div class="grid cards" markdown>

- **[Install `rx`](installation.md)**  
  Binary download, build from source, runtime dependencies.

- **[10-minute Quickstart](quickstart.md)**  
  Install, run your first trace, build an index, launch the API.

- **[CLI reference](cli/index.md)**  
  Every subcommand with flags, defaults, and realistic examples.

- **[HTTP API reference](api/index.md)**  
  Endpoints, request/response schemas, OpenAPI, webhooks.

- **[Concepts](concepts/index.md)**  
  Chunking, byte offsets vs line numbers, caching, signatures, rules, security.

- **[Performance & tuning](performance.md)**  
  Benchmarks, worker-count advice, when to build an index.

- **[History](MIGRATION.md)**  
  What each wire contract changed, and what to do when you upgrade.

</div>

## Version and license

- Version: the release tag (`rx --version` prints it); see the
  [releases](https://github.com/wlame/rx-go/releases)
- License: MIT
- Source: <https://github.com/wlame/rx-go>

## See also

- [Configuration reference](configuration.md)
- [Troubleshooting](troubleshooting.md)
