# Known differences from rx-rust

rx-rust is the reference implementation of rx; rx-go follows it with the
same commands, flags, exit codes, `--json` documents, HTTP routes and
bodies, and the same cache files. This page lists the places where the
two differ in a way you can see, each kept on purpose.
Most of them concern damaged input, error texts or edge cases of the
HTTP stack; none changes a line number, a byte offset or a match of an
ordinary search.

## Searching

- **`rg` is needed.** rx-go runs the `rg` it finds on `PATH` and stops
  with `rg not found` (exit 1) when there is none; rx-rust has
  ripgrep's code built into the binary and searches without it. `-P`
  (PCRE2) works in rx-go when the installed `rg` was built with PCRE2;
  in rx-rust it is always available.
- **The Unicode tables depend on the installed `rg`.** An `rg` built
  with newer Unicode tables also matches, for `\w`, `\b` or `\p{L}`,
  letters that were added to Unicode later, so rx-go's answer for such
  characters depends on the `rg` on the host. rx-rust's tables are
  compiled into the binary and match the same characters on every
  machine.
- **A capped search returns the matches found first.** With
  `--max-results=N`, rx-go returns the N matches its parallel scan found
  first, so two runs may return different matches, and it may leave some
  line numbers at `-1` (see
  [the matches a capped search returns](cli/trace.md#the-matches-a-capped-search-returns-are-arbitrary)).
  rx-rust returns the first N matches in file order, the same N on every
  run, and numbers every match it keeps.
- **Interrupting a search.** On Ctrl-C or SIGTERM during `rx trace` with
  human output (without `--signatures`) or during `rx logs trace`, rx-go
  finishes the search, prints the answer and exits 5; the finished
  search writes its trace-cache entry as any search does. rx-rust stops
  at once, prints nothing, writes no trace-cache entry and exits 5.
- **Key order of `rx trace --json`.** Both write the document while the
  search runs, with `time` after `matches`. rx-go writes the windows of
  `context_lines` sorted by key, rx-rust in answer order. The members and
  their values are the same; JSON key order is not part of the contract.
- **Capped search of a compressed stream.** When the cap is reached in a
  gzip, bzip2, xz or plain zstd file, rx-go may read further: it may list
  a gzip file in `skipped_files`, or add a `not searched in full` note for
  damage it meets past the cap. rx-rust stops searching there and
  reports nothing from the text after it.
- **A plain file that fails part-way.** When a chunk of a plain file
  fails part-way (a read error, or with several patterns a line no
  pattern alone matches), rx-go keeps the matches of the chunks before
  the failing one only; rx-rust also keeps those of the pieces of up to
  4 MiB of the failing chunk it searched before the failure. Both list
  the file as `not searched in full: …; the matches before the failure
  are kept`.
- **When `rx trace --json` writes its first byte.** Both stop on a
  first Ctrl-C or SIGTERM after the document began and finish it with
  the matches found so far (exit 5), and print nothing before it. rx-go
  writes the document per finished file (with several patterns, every
  64 files or 8 MiB), rx-rust per piece of a file, so on one large file
  a signal before that file ends prints nothing in rx-go where rx-rust
  prints the matches so far; a compressed or seekable file still being
  read keeps none of its matches in rx-go.

## Regular expressions

rx-go searches `trace` patterns with the `regex` crate inside `rg`, and
uses Go's `regexp` for the signature catalogue and for the
`rx samples --regex` highlight. rx-rust runs the `regex` crate
everywhere, with PCRE2 behind `-P`. Where the two engines read a pattern
differently, the signature findings and the highlight differ:

- `\b`, `\B`, `\w`, `\d` and `\s` are ASCII-only in Go and
  Unicode-aware in rx-rust. A finding next to a non-ASCII letter (`é`,
  `ſ`) can be missing in one of them, or one character wider in
  rx-rust.
- Some patterns are read only by one engine: Go accepts octal escapes
  (`\141`), `\Q…\E` and groups nested deeper than 250, which rx-rust
  refuses; Go refuses `a*+`, which rx-rust accepts; `[a&&b]` is a class
  intersection only in rx-rust. rx-go refuses at load a user signature
  whose regex Go's parser refuses, in Go's words (`rx signatures check`
  names it, and the signature is missing from the catalogue); rx-rust
  refuses at load what its own engine refuses, in that engine's words.
- **The derived keywords of a user signature.** A signature without a
  `keywords` field gates on clauses derived from its anchor. rx-go
  derives them from Go's parse of the regex, rx-rust from the parse of
  the engine that matches it, so `keywords` in `rx signatures --json`,
  `rx signatures show` and `GET /v1/signatures` can differ for a user
  signature (often a shorter literal or one clause fewer in rx-go: for
  `abc|abd` rx-go shows none, rx-rust `[abc, abd]`). The findings are
  the same: either set only rules out lines the regex cannot match. The
  built-in signatures show the same clauses in both.

`trace` patterns themselves are compiled by the same crate in both and
match alike.

Two differences are in words only:

- **No costly redacting anchor warning.** rx-rust's `rx signatures
  check` warns of a redacting anchor whose search can read on past its
  match (`costly redacting anchor: …`) and counts one more warning;
  rx-go gives none, since Go's `regexp` has no automaton to walk for it.
  The scan, the masking and every `--json` and HTTP answer are the same.
- **A character outside a rule's language.** The sentence `'X' is not
  part of a condition` writes some characters by number in rx-go
  (`'\u{1fae9}'`) that rx-rust shows as they are: Go's Unicode tables are
  older.

## Compressed files

- **`rx compress` output bytes.** rx-go encodes zstd with a Go encoder,
  rx-rust with libzstd. The text, the frame boundaries, the frame count
  and the seek table are the same, and each reads the other's files; the
  compressed bytes differ, so `compressed_size`, `compression_ratio`,
  `size_bytes` and the frames' `compressed_offset` differ too.
- **Damaged compressed data.** On damaged compressed input the two
  backends may give different text, matches, skip reasons and exit
  codes; on healthy input they are equal. rx-go's decoders hold some text
  back or refuse other shapes (a zstd block larger than its window is
  "too large to read" in rx-go and damage in rx-rust), and rx-go checks
  every zstd block's literals, as rx-rust does only with
  [`RX_ZSTD_CHECK_BLOCKS`](configuration.md#compressed-files) on: with
  it off (rx-rust's default), a frame without a checksum whose literals
  are damaged can give rx-rust wrong text where rx-go names the damage.
  The words of a decoder's error differ too; an xz block whose LZMA2
  chunk is cut or whose recorded packed size is wrong is read on through
  by rx-go and stopped at that chunk by rx-rust (in `.xz` files and in
  xz-compressed journal entries).
- **Very large `rx compress` worker counts.** A `--workers` count above
  what the process can allocate makes rx-go crash; rx-rust compresses.

## Time zones

On a host without system zone files, rx-go reads zones from the
time-zone database built into it, which is a different release from the
one bundled in rx-rust. A zone whose rules changed between the two
releases gives different local times under `RX_LOG_TZ`, `RX_QUERY_TZ`,
`--file-tz` and `local`. On a host with zone files both read the same
files.

## HTTP server

- **Concurrency.** rx-go limits only its signature scans to `RX_WORKERS`
  at a time; rx-rust also runs at most `RX_WORKERS` search, index and
  samples calls at the same time, and later ones wait for a free worker.
- **Request parsing.** A request target holding `"`, `<` or `>`, a
  `0x7f` byte, or a `#` is served by rx-go or answered `400` with a
  text; rx-rust gives such a target an empty `400`, closes the
  connection on `0x7f`, and ends the target at `#`.
- **Wire details.** Reason phrases follow the HTTP library (rx-go writes
  `413 Request Entity Too Large` where rx-rust writes
  `Payload Too Large`); rx-rust uses chunked framing instead of
  `Content-Length` for some answers; header names may differ in case.
- **Timeouts.** A client that stops in the middle of the request line
  gets `400` from rx-go and is closed without an answer by rx-rust;
  rx-rust also closes an idle keep-alive connection after 10 s.
- **Dates.** An RFC 850 date in `If-Modified-Since` and the other
  conditional headers whose zone abbreviation is one the server's own
  zone uses is read by rx-go with that zone's offset; rx-rust reads it
  as UTC, whatever zone abbreviation it carries.
- **Several unexpected body properties** in a `422` answer are listed in
  a random order by rx-go and in body order by rx-rust.
- **Viewer bundle.** rx-go installs a few malformed tar shapes rx-rust
  refuses, and refuses one (a zero block followed by entries) that
  rx-rust installs. When an `RX_FRONTEND_PATH` build holds a link that
  climbs out of its directory, rx-go serves the file outside; rx-rust
  serves no file through it.

## Outgoing requests (webhooks and the viewer download)

- **Proxies.** rx-go reads `HTTP_PROXY` and `HTTPS_PROXY` per scheme;
  rx-rust reads `ALL_PROXY` first and uses one proxy for both schemes,
  with its own `NO_PROXY` matching. Neither uses a proxy for the
  loopback.
- **TLS roots on Linux.** Both read the roots Go's `crypto/x509` reads:
  the first bundle file of its list that exists and every file of its
  certificate directories, with `SSL_CERT_FILE` replacing only the
  bundle file and `SSL_CERT_DIR` only the directories. rx-go reads them
  once per process, rx-rust each time it makes a client. In a file
  holding a PEM block the reader refuses, rx-go skips that block and
  rx-rust reads none of the blocks after it. A refused certificate is
  worded by each one's TLS library.
- **Query bytes.** `<`, `>`, `"`, a space or a byte that is not UTF-8 in
  a hook URL's query is sent as given by rx-go and percent-encoded by
  rx-rust; a receiver parses the same query.
- **Errors.** A panic inside a webhook delivery ends rx-go's process;
  rx-rust logs it and keeps running. The words of a download error (a
  damaged archive, a connection failure, a timeout) differ.

## Metrics

`/metrics` carries the same `rx_*` families, labels and buckets in both.
rx-go also carries the Go runtime families (`go_*`), and the standard
process collector's `process_*` families on macOS as well as on Linux
(seven on macOS); rx-rust carries no `go_*` family, and the nine
`process_*` families on Linux only.
`rx_index_cache_misses_total` can count more misses in rx-go after a
capped search, because rx-rust numbers the kept lines without an index
lookup.

## Log messages

- The `error=` value of a `trace_file_unreadable` record is `rg`'s own
  text or Go's wrapped error in rx-go; rx-rust writes its own text
  (`read <path>: <error>`), since it runs no `rg`.
- An `index_unreadable` warning about several broken time points names
  them in a random order in rx-go and in a fixed order in rx-rust.
- A trace-cache directory that cannot be read (mode `0300`) cannot take
  a new entry in rx-rust, which logs `trace_cache_write_failed` and
  answers from the scan, with the same answer.

## Cache files

- **A cache file edited by hand.** A trace-cache, index or
  findings-cache file that is valid JSON but not in the form rx writes
  (a key in another letter case or given twice, an unknown key in a
  trace-cache entry, a document that is not an object, or a string
  holding a byte that is not UTF-8) is read by rx-go as Go's
  `encoding/json` reads it (keys in any case, the last of a repeated
  key, such a byte as U+FFFD), and rx-go may answer from it; rx-rust
  takes the file as absent and answers from a scan or a rebuild, the
  file's true answer. A file either backend wrote is never in this case.

## Working directory

On macOS, run from a directory that was removed after you entered it,
rx-go can sometimes resolve the working directory where rx-rust cannot.

## Builds

rx-rust is released in two builds: full, with every command, `rx serve`,
webhooks and signatures, and core, a smaller program without those three
parts. rx-go has one build, which corresponds to rx-rust's full build;
it has no core build. Everything on this page compares rx-go with
rx-rust's full build.
