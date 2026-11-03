# `rx index`

Build, inspect, or delete line-offset indexes for fast line-number-to-byte
lookups on large files.

## Synopsis

```text
rx index PATH [PATH ...] [flags]
rx index PATH --info                 # inspect cached index
rx index PATH --delete               # remove cached index
```

## Description

A **line index** is an on-disk JSON file that maps line numbers to byte
offsets via sparse checkpoints (typically one checkpoint every few
hundred kilobytes). Once an index exists, any operation that needs to
seek to a specific line can do so in O(1) — without an index, the same
operation scans the file linearly counting `\n`s.

`rx index` builds, re-uses, inspects, or deletes these indexes. With a
valid index already stored it is effectively free: `rx index` on a
465 MB log then takes 11 ms, process start included.

By default, `rx` only indexes files **≥ 50 MB**. Smaller files don't
need the overhead — a linear scan is fast enough. The threshold is
configurable via [`RX_LARGE_FILE_MB`](../configuration.md) or the
`--threshold` flag.

## Flags

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `-f`, `--force` | `bool` | `false` | Rebuild even if a valid cached index exists |
| `-i`, `--info` | `bool` | `false` | Print cached index metadata; do not build |
| `-d`, `--delete` | `bool` | `false` | Remove the cached index file |
| `--json` | `bool` | `false` | Emit machine-readable JSON |
| `-r`, `--recursive` | `bool` | `false` | Recurse into directory paths, in every mode |
| `--threshold` | `int` | `RX_LARGE_FILE_MB` (50) | Minimum file size in MB to index; `0` indexes every file. Leave unset to use `RX_LARGE_FILE_MB`. From -8796093022208 to 8796093022207 (the sizes whose byte count fits in 64 bits); another value exits 2 |

Mode flags have a priority order: `--delete` > `--info` > build.

A directory reads the same files in every mode: those directly in it,
or every file below it with `-r`. `--info` on a directory lists the
files among them that have an index, one line each; a directory where
none has one exits 3 (`No index found for <dir>`). `--delete` removes
the index of each such file (`deleted index for <file>`), or prints
`no index found for <dir>` when there was none.

`-a`, `--analyze` and `--analyze-window-lines` are gone: signatures
replaced the index analysis. Each of them, with any value, prints
`Error: --analyze was replaced by: rx trace --signatures PATH` (the
window flag says it was removed with `--analyze`, and names the same
replacement) and exits 2 before anything is read. See
[`rx trace --signatures`](trace.md) and
[Signatures](../concepts/signatures.md).


### Global flags

Two flags are declared on the root command, so every subcommand accepts
them and they may be written before or after the subcommand name:

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--hidden` | `bool` | `RX_HIDDEN` or `false` | Include entries whose name starts with a dot |
| `--search-root` | `string[]` | `RX_SEARCH_ROOTS` or no sandbox | Restrict file access to this directory (repeatable) |

A path outside every configured root exits 4. A root that does not exist
is a usage error and exits 2. With neither the flag nor the variable set
there is no sandbox. See [Security](../concepts/security.md).

Every path given is processed, and each failure is reported in the
output. The command then exits 3 when every failure was a file that does
not exist, 4 when every failure was a path outside the roots or a file
the process may not read (`permission denied`, the words and the code
`rx trace` and `rx samples` give it), and 1 when the failures were of
different kinds. `--info` over several paths prints an entry for each
and exits 3 when one of them has no index (`Error: One or more paths
have no index`); one path without an index exits 3 with `No index
found for <path>`. `--delete` of a path without an index prints `no
index found for <path>` and is no failure.

A file or subdirectory that a walk of a directory meets and may not
read is not a failure: it is listed under `skipped` with the reason
`permission denied`, and the rest of the tree is indexed, as
`rx trace` searches the rest of it.

## Output

`rx index` prints one line per indexed file:

```text
Indexed 1 files in 0.1s
  /var/log/app.log: 12 lines, 245.00 B
```

The line counts and line-length statistics are in `--json` and
`--info --json`. When nothing was indexed the output is
`No files indexed.` Skipped files follow the indexed ones, each with
its reason:

```text
No files indexed.
Skipped 2 files:
  /var/log/tiny.log: file size 17 bytes is below threshold 52428800 bytes
  /var/log/logs.tar.gz: not a text file: a NUL byte in the first 8 KiB of its decompressed text
```

rx-python prints the same layout, except that it gives only the count of
skipped files.

## Examples

### Build an index

```bash
rx index /var/log/audit-2026-03.log
```

Builds a line-offset index and stores it under
`~/.cache/rx/indexes/audit-2026-03.log_<hash>.json`. Next time
`rx samples` or `rx trace` runs against this file, it will use the
cached index for line-number lookups.

Output:

```text
Indexed 1 files in 1.2s
  /var/log/audit-2026-03.log: 3,528,914 lines, 403.71 MB
```

### Inspect without rebuilding

```bash
rx index /var/log/app.log-2031061408 --info
```

Output:

```text
Index for: /var/log/app.log-2031061408
  file_type: text
  size_bytes: 442153633
  created_at: 2031-06-20T03:12:41.583207Z
  line_count: 1300000
  index_entries: 422
  time_format: iso, at the start of each line, no zone, read as UTC
  first_timestamp: 2031-06-14 08:00:04.217 (line 1)
  last_timestamp: 2031-06-14 08:59:08.141 (line 1300000)
  timestamped_lines: 1288102
  backward_steps: 0
```

`index_entries` is the number of checkpoints in the sparse line-index —
a function of file size and line density, not of line count directly.

The last five lines are the index's
[time section](../concepts/line-indexes.md#the-time-section), which every
build records:

- `time_format` names the detected format, where the timestamp sits
  (`at the start of each line` or `inside the line`), the day order of a
  slash date, and how a timestamp's zone is read: `no zone, read as UTC`
  for a file whose timestamps carry none, or `with zones (first +02:00)`.
  A format without a year adds `year from the file's mtime`. A file with
  no timestamp format shows `time_format: none recognized` and no other
  time line.
- `first_timestamp` and `last_timestamp` are the first and the last
  timestamped line, with their line numbers. A file without zones shows
  the wall-clock time as written (`2031-06-14 08:00:04.217`); a file
  with zones shows the UTC instant (`2026-10-06T10:34:56.123Z`).
- `timestamped_lines` counts the lines that carry a timestamp.
- `backward_steps` counts the lines whose timestamp is more than one
  second earlier than the latest one before them, with the largest step
  when there is one: `backward_steps: 3 (largest 2500 ms)`.

### The journal section

The index of a systemd journal ends with what the build found reading
its text. A damaged journal is indexed all the same, since its text is
a fixed function of its bytes; the section says what that text lacks:

```text
  journal:
    state: archived
    entries: 12
    shown: 3
    without_message: 0
    left_out: 1
    not_reached: 8
    first_damaged_entry: 3 (the ENTRY object at offset 1160 has size 0)
```

- `state` is the header's: `online` (a writer has the journal open, or
  had it when it stopped without closing it), `offline` or `archived`.
- `entries` is the number of entries the header counts, which is
  `shown` (the entries in the text) plus `without_message` (entries
  with no `MESSAGE` field, which `journalctl` does not show either) plus
  `left_out` (damaged entries left out of the text) plus `not_reached`
  (the entries after the place where the entry list breaks off).
- `first_damaged_entry` is the first entry left out or not reached, by
  its 1-based number in the order of the entry list, with the reason;
  `none` for a journal read whole.

`--info --json` and `--json` give the same section as the `journal`
object, with the header's `compact` mode, `seqnum_id` and `head_seqnum`
and `tail_seqnum` besides; it is `null` for a file that is not a
journal. `rx trace` lists a damaged journal it searched to the end of
its text as `not searched in full` (see
[skipped files](trace.md#skipped-files-and-their-reasons)).

### Force a rebuild

```bash
rx index /var/log/audit-2026-03.log --force
```

Rebuilds even if a valid index exists. Useful after a file was modified
in place without the mtime changing (rare; happens with some rsync
configurations).

### Multiple files, recursive

```bash
rx index /var/log/ --recursive
```

Recursively walks `/var/log/`, indexes any file meeting the size
threshold, and reports each file as [Output](#output) shows; `--json`
reports the envelope below. The walk skips entries
whose name starts with a dot unless `--hidden`, and follows a symbolic
link only when naming its target would be allowed: with `--search-root`,
a link that leads outside every root, into a hidden entry, back to a
directory being walked or into a directory already walked is listed in
`skipped` and `skip_reasons` with the reason, and nothing is indexed
for it. See
[Symlinks inside a directory search](../concepts/security.md#symlinks-inside-a-directory-search).
`rx scan --recursive` and `POST /v1/index` on a directory walk it the
same way and list the same files in the same order.

```bash
rx index /var/log/ --recursive --json | jq '.indexed | length, .skipped | length, .errors | length'
```

The response envelope:

```json
{
  "indexed": [ { ... }, ... ],
  "skipped": [ "/var/log/tiny.log", "/var/log/logs.tar.gz" ],
  "skip_reasons": [
    { "path": "/var/log/tiny.log", "reason": "file size 17 bytes is below threshold 52428800 bytes" },
    { "path": "/var/log/logs.tar.gz", "reason": "not a text file: a NUL byte in the first 8 KiB of its decompressed text" }
  ],
  "errors":  [ { "path": "/var/log/broken", "error": "permission denied" } ],
  "total_time": 12.34
}
```

Below-threshold files, files that are not text, files rx refuses to
decompress (`decompressing it needs more than 128 MiB at once: …`, see
[Compression](../concepts/compression.md#how-rx-decides-what-a-file-is)),
and files or subdirectories a walk may not read land in `skipped` (not `errors`) — rx-go treats this as a normal outcome, not a failure.
`skip_reasons` gives the reason for each, in the same order, in the
words `POST /v1/index` answers its `400` with.

### Threshold override

```bash
rx index /tmp/small.log --threshold=1
```

Index a 1 MB file even though the default threshold is 50 MB. Useful
for testing or small-file benchmarks.

### Delete a cached index

```bash
rx index /var/log/audit-2026-03.log --delete
```

Removes the cache file. A subsequent build command rebuilds from
scratch.

```bash
rx index /var/log/ -r --info      # one line per indexed file below /var/log/
rx index /var/log/ -r --delete    # removes each of those indexes
```

### JSON output for automation

```bash
rx index /var/log/audit-*.log --json \
    | jq '.indexed[] | {path, line_count, index_path}'
```

The `indexed[].index_path` field is the absolute path to the on-disk
cache — useful when piping to other tools that need to open it.

`indexed[].time_index` is the whole time section, `max` (the line with
the highest timestamp), `max_before` and `zone_offsets` included, or
`null` for a file with no timestamp format:

```bash
rx index /var/log/app.log-2031061408 --json \
    | jq '.indexed[0].time_index | {format, timestamped_lines, first, last, max, backward_steps}'
```

`indexed[].journal` is the [journal section](#the-journal-section) of a
systemd journal's index, or `null` for any other file:

```bash
rx index /var/log/journal/system.journal --threshold=0 --json \
    | jq '.indexed[0].journal | {left_out, not_reached, first_damaged_entry, damage_reason}'
```

## How it works

### Index structure

The on-disk format is a JSON file containing:

- The format `version` (12) and the source's path, size, mtime, inode,
  device, ctime and fingerprint (for cache validation)
- File type (`text`, `compressed`, `seekable_zstd`)
- A `line_index` list of `[line, offset]` entries (`[line, offset, frame]`
  for a seekable `.zst`)
- The time section, `time_index`: the timestamp format of the lines,
  the first and last timestamps, and the latest timestamp before each
  checkpoint (`null` when no format is recognized)
- The journal section, `journal`, of a systemd journal: what a read of
  its text found (`null` for any other file)
- The line counts and line-length statistics of the text (not for a
  seekable `.zst`)

Checkpoints are sparse — not every line is in the index. The builder
emits a checkpoint every fixed byte distance (`index_step_bytes`),
which keeps the JSON small while still enabling O(1) seeks.

### Cache validation

When loading a cached index, `rx` checks:

1. Source path size matches the cached `source_size_bytes`
2. Source path mtime matches the cached `source_mtime_ns`, in
   nanoseconds since the Unix epoch, whatever the time zone
3. The inode, its device, the ctime and a fingerprint of the file
   match `source_inode`, `source_device`, `source_ctime_ns` and
   `source_fingerprint`
4. The index's `version` is the current format version (12); an index
   of another format version is treated as absent

Any mismatch triggers a rebuild. There is no TTL-based expiry — a
cache entry is valid as long as the source file hasn't changed. See
[concepts/caching](../concepts/caching.md).

### Performance characteristics

Measured with the files in the page cache:

- **Warm read** (valid cache): 11 ms for the 465 MB log.
- **Cold build**: one sequential pass; 120 ms for the 465 MB log,
  2.7 s for a 6.3 GB log, the time section included. Slower when the
  file comes from disk.
- **Memory**: the builder keeps only the sparse checkpoints; peak RSS
  was 16 MB for the 465 MB log and 17 MB for the 6.3 GB log.

## Tips and gotchas

!!! tip "Index once, query many"
    `rx index` costs seconds to minutes depending on file size. Every
    subsequent `rx trace` or `rx samples` on the same file pays zero
    index cost. Always index files you'll query repeatedly.

!!! note "Below-threshold ≠ error"
    When a file is smaller than the threshold, its path appears in the
    `skipped` list of the JSON output and the command still exits 0.
    Scripts that check exit codes won't break on small files.

!!! note "A seekable `.zst` is indexed by its frames"
    A *seekable* zstd — one produced by [`rx compress`](compress.md) —
    is indexed frame by frame rather than by a byte step. The index
    records which lines each frame holds, so
    `rx samples big.log.zst --lines=25000` decompresses the frame that
    holds line 25,000 instead of the whole stream. `file_type` is
    `seekable_zstd`, the checkpoints carry a frame number, and `frames`
    holds each frame's line range.

    `rx compress` builds this index for you unless you pass
    `--no-index`. A seekable index leaves the line-length statistics
    out, as rx-python's does: `line_count` comes from the frame table,
    and `line_length`, `longest_line`, `line_ending` and
    `empty_line_count` are `null`.

!!! warning "Other compressed formats have no random access"
    gzip, bzip2, xz and plain (non-seekable) zstd are indexed through
    their decompressor, so the line numbers and byte offsets describe
    the text inside — but a lookup still streams from the start,
    because the format offers nowhere else to begin. A compressed tar
    archive (`.tar.gz`, `.tgz` and the like) is not
    text, by the rule every command applies (see
    [Compression](../concepts/compression.md#how-rx-decides-what-a-file-is)):
    `rx index` lists it under `skipped` with a reason that starts with
    `not a text file`, and `POST /v1/index` answers `400` with
    "not a text file: …: <path>". No index is built for it.

!!! note "A systemd journal is indexed through its text"
    A journal (a file that starts with `LPKSHHRH`) is indexed like a
    gzip file: the line numbers and byte offsets describe the text
    `journalctl --utc -q -o short-iso-precise` would print, `file_type`
    is `compressed`, and the index ends with the
    [journal section](#the-journal-section). A damaged journal is
    indexed all the same. journald changes a live journal after every
    write, so the index of an active `system.journal` is out of date
    after each one and the next command builds it again from the first
    entry (see
    [Journal files](../concepts/journal-files.md#live-journals)). The
    index of a rotated archive stays valid.

## See also

- [concepts/line-indexes](../concepts/line-indexes.md) — what indexes are and when to build one
- [concepts/caching](../concepts/caching.md) — cache layout and invalidation
- [`rx trace`](trace.md) — search with index-aware line numbers
- [`rx samples`](samples.md) — retrieve content by line number
- [api/endpoints/line-index](../api/endpoints/line-index.md) — indexing over HTTP
