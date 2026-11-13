# `rx compress`

Encode a file as seekable zstd — a zstd variant with random-access
decompression.

## Synopsis

```text
rx compress PATH [PATH ...] [flags]
rx compress PATH -o OUTPUT.zst [flags]
rx compress PATH --output-dir=DIR [flags]
```

## Description

`rx compress` produces **seekable zstd** files: streams written as
multiple independent frames, with a seek table appended in a skippable
frame. Any compliant zstd decoder can read the file as plain zstd; a
seek-aware decoder (including `rx samples`) can jump directly to any
frame without decompressing everything before it.

The trade-off: seekable zstd is larger than a monolithic zstd file,
because each frame restarts the compression context. On a 465 MB
application log, the default 4 MiB frames gave 47.8 MB where `zstd -3`
gave 41.6 MB. For files that will be searched, sampled, or
line-indexed repeatedly, the random-access gain outweighs the size
cost.

### Compressed input

The output always holds the input's **text**. A plain file is encoded
as it is. A gzip, bzip2, xz or plain (not seekable) zstd file is
decompressed on the fly and its text is encoded, so a trace of
`app.log.zst` written from `app.log.gz` finds the same matches, line numbers and offsets as a
trace of the decompressed `app.log`, and its index counts the text's
lines. The format is recognized by the leading magic bytes, never by
the extension (see [Compression](../concepts/compression.md#how-rx-decides-what-a-file-is)). The text is
streamed through the encoder, never held in memory whole, and
`decompressed_size` reports its size.

A systemd journal is read the same way: the output holds the text
`journalctl --utc -q -o short-iso-precise` prints for it, and a trace
of the `.zst` finds the matches, line numbers and offsets of a trace of
the journal. Its name carries no compression suffix, so `.zst` is
appended to the whole name:

```bash
rx compress demo.journal
```

```text
wrote demo.journal.zst (3619 bytes → 773 bytes, 4.68x) in 1 frames
```

The 3,619 bytes are the size of the text, not of the journal file; see
[Journal files](../concepts/journal-files.md). Entries rx cannot read
are not in the text, so they are not in the output; a damaged journal's
copy is still written (exit 0), and one warning on stderr names the
damage with the counts `rx trace` gives:
`WARN journal_damaged path=damaged.journal left_out=3 not_reached=0`.

The default output name is the input's name with its compression
suffix (`.gz`, `.gzip`, `.bz2`, `.bzip2`, `.xz`, `.zst`, `.zstd`, in any
case) replaced by `.zst`, since the output holds the text:
`app.log.gz` becomes `app.log.zst`. Any other name gets `.zst`
appended: `app.log` becomes `app.log.zst`. The suffix decides, not the
file's bytes. An output that already exists is refused without
`--force`. A plain zstd input named `app.log.zst` would get its own
name, so it is refused unless `--output` names another file; use
`--output` for any other name.

The output is written to a hidden temporary file
(`.rx-compress-*.tmp`) in the output's directory, synced to disk, and
only then put under its name, so the name holds either what it held
before or a whole output. Without `--force` the name must still be
free at that moment: a file that appeared there during the run is left
alone and the run fails with `output file already exists`. With
`--force` the output replaces whatever holds the name; a symbolic link
there is replaced itself, never written through. Without `--force` a
link counts as an existing output, even one that leads nowhere. Two
runs that write one output each write their own file: without
`--force` one of them fails, with it the last one to finish stays.
`compressed_size` is the size of the file the run wrote.

The output has the input's read and write permission bits, never an
execute bit, less the umask: a `-rw-------` log gives a `-rw-------`
`.zst`, a `-rw-r--r--` log a `-rw-r--r--` one. The temporary file is
created with those bits, so the output is never readable more widely
than its input, not even while it is written. The same rule holds with
`--force` and for `POST /v1/compress`.

Three inputs are refused, and nothing is written for them:

| Input | Message |
|---|---|
| A file whose text is not text: a NUL byte in its first 8 KiB, or in the first 8 KiB of its decompressed text, as in a compressed tar archive (`.tar.gz` and its kin), a binary file or UTF-16 text | `not a text file: …` with the reason, for example `not a text file: a NUL byte in the first 8 KiB of its decompressed text` |
| A file that is already seekable zstd | `already a seekable zstd file (use --force to re-encode it)`: rx reads it as it is. With `--force` its text is encoded again with this run's `--frame-size` and `--level` |
| An output path that is the input file, by any name (the default name of a plain `app.log.zst` included) | `the output path is the input file (use --output to name another file)`: the input would be replaced by its own compressed form. `--force` does not lift it |

A truncated or corrupt compressed input fails that file with the
decoder's error. The temporary file is removed, and the output name is
left as it was: nothing is created there, and with `--force` the file
it would have replaced stays. A run killed outright (`kill -9`) leaves
its hidden temporary file and nothing under the output name.

## Flags

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `-o`, `--output` | `string` | the default output name, beside `PATH` | Output file path (single-file only). The default name is `PATH`'s base name with a compression suffix replaced by `.zst`, or with `.zst` appended (see [compressed input](#compressed-input)) |
| `--output-dir` | `string` | — | Output directory; uses the default output name inside |
| `--frame-size` | `string` | `4M` | Target frame size: `B`, `K`/`KB`, `M`/`MB`, `G`/`GB`; from 1 byte to 128 MiB |
| `-l`, `--level` | `int` | `3` | zstd level `1`-`22`; the encoder has four settings: `1`, `2`-`5`, `6`-`9`, `10`-`22` |
| `-f`, `--force` | `bool` | `false` | Overwrite existing output; re-encode an input that is already seekable zstd |
| `--build-index` | `bool` | `true` | Build the frame index for the `.zst` that was written |
| `--no-index` | `bool` | `false` | Turns `--build-index` off |
| `--workers` | `int` | `1` | Parallel encoder goroutines; `1` or more |
| `--json` | `bool` | `false` | Emit machine-readable JSON |

`--output` and `--output-dir` are mutually exclusive. `--output` is
only valid with exactly one input path.

Two input paths that would be compressed to one output are refused
before anything is written, with or without `--force`, and the command
exits 2: `rx compress app.log app.log.gz` (both default to
`app.log.zst`), the same path given twice, or two inputs with one
default name under `--output-dir`. Compress them in separate commands
and name another output with `--output`:

```text
Error: Both app.log and app.log.gz would be compressed to app.log.zst; compress them in separate commands and name another output with --output
```

`Ctrl-C` (SIGINT) or SIGTERM stops the encoding: the temporary file is
removed, nothing is written under the output name, files after the
current one are not started, and the command exits 5.

With several inputs, each file's lines are printed as soon as that file
is done, in input order: its `wrote …` line on stdout (and a `Warning:`
line on stderr when its index could not be built), or its `Error:` line
on stderr. `rx compress a.log b.log`, where each file takes ten minutes,
prints the line of `a.log.zst` after ten minutes and the line of
`b.log.zst` after twenty, so a long batch shows its progress. `--json`
writes its one document after the last file.

When search roots are configured, the destination is validated against
them exactly like the input path: `--output`, `--output-dir` and the
derived default output path must all resolve inside a root, or the file
is reported as failed and nothing is written. See
[the path sandbox](../concepts/security.md#path-sandbox-search-root).

### Frame size parsing

The `--frame-size` value is parsed case-insensitively. These are all
equivalent to 4 MiB:

```text
4M      4MB     4m      4mb     4194304
```

A bare integer is interpreted as bytes. A number before a suffix may have
a fractional part: `1.5M` = 1572864 bytes (the product is truncated
toward zero). Spaces around the value and between the number and the
suffix are allowed. Nothing else is read as a number: `1_000K`,
`0x1p4K`, `1e3K`, `.5M`, `1.M`, `infK` and `NaNB` exit 2 with
`Error: Frame-size "1e3K": strconv.ParseFloat: parsing "1E3": invalid syntax`.

A frame holds at least one byte and at most 128 MiB:
`--frame-size=0`, `-1`, `0B` and `0.1B` (which rounds to 0 bytes) exit 2
with `--frame-size must be at least 1 byte`, and `--frame-size=2G` exits
2 with `--frame-size must be at most 128 MiB, got 2G`. A frame is held
whole in memory while it is compressed, and a file with frames above
128 MiB could only be read as one plain zstd stream, without its seek
table. So a frame never holds more than 128 MiB of text when a line
break lets it end there: a frame that would run on past 128 MiB to the
end of its line ends at its last line break within the 128 MiB instead,
and the rest of its text starts the next frame. A single line longer
than 128 MiB is one frame of its own, and rx reads that file as one zstd
stream. `--workers=0` or a negative count exits 2 with `--workers must be
1 or more`. Every flag is checked before `--output-dir` is created, so a
usage error leaves no directory behind.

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
not exist, 4 when every failure was a path outside the roots, and 1 when
the failures were of different kinds.

## Examples

### Default encode

```bash
rx compress /var/log/audit-2026-03.log
```

Produces `/var/log/audit-2026-03.log.zst` with 4 MiB frames at zstd
level 3, and its index. Stdout, for a generated 500 MB application log:

```text
wrote /var/log/audit-2026-03.log.zst (523830270 bytes → 100022260 bytes, 5.23x) in 125 frames
```

The 5.23x ratio reads as "source-size / compressed-size" — i.e., the
file shrank to about 19% of its original size.

### Tune the frame size

```bash
rx compress /var/log/audit-2026-03.log --frame-size=1M
```

1 MiB frames — about four times as many frames and a worse ratio: on
a 465 MB application log, 429 frames and 95.3 MB (5.11x) against 114 frames and
47.8 MB at 4 MiB. Smaller frames mean finer-grained random access: a
line-index lookup decompresses only the enclosing 1 MiB instead of
4 MiB. See [frame size trade-offs](../concepts/compression.md#frame-size-trade-offs).
The largest frame is 128 MiB.

Use smaller frames when:

- You'll be doing many small-range samples across the file
- Memory is tight and decompressing 4 MiB at a time is too much
- The file is written once and queried often

Use larger frames (`8M`, `16M`) when:

- Compression ratio matters more than seek granularity
- The file is mostly sequentially scanned rather than randomly accessed

### Higher compression level

```bash
rx compress /var/log/audit-2026-03.log --level=19
```

The encoder has four settings, and levels 10 to 22 all use the
strongest one: `--level=19` writes the same file as `--level=10`. On
the 465 MB log it took 4.84 s against 0.71 s for the default and wrote
43.2 MB against 47.8 MB. See
[compression levels](../concepts/compression.md#compression-level).

### Custom output path

```bash
rx compress /var/log/audit-2026-03.log -o /backup/audit-2026-03.zst
```

### Output directory

```bash
rx compress /var/log/audit-*.log --output-dir=/backup/logs/
```

Each input file is written to `/backup/logs/<basename>.zst`
(`audit-2026-03.log.zst`; a `.gz` input loses its `.gz`). The
directory is auto-created with permissions `0750` if it doesn't exist.

### Parallel encoding

```bash
rx compress /var/log/audit-2026-03.log --workers=4
```

Spawns 4 encoder goroutines, each producing one frame at a time. On a
16-core Mac the 465 MB log took 0.29 s instead of 0.71 s at the default
level, and 1.71 s instead of 4.77 s at level 19. The output is the same
for any worker count. I/O is single-threaded at the output side, so
extreme worker counts provide diminishing returns.

### Compress a gzipped log

```bash
rx compress /var/log/audit-2026-03.log.gz
```

Writes `/var/log/audit-2026-03.log.zst`, which holds the text of the
gzipped log: `rx trace` and `rx samples` on it answer as on the
decompressed file, and `samples --lines=N` decompresses one frame.

### Re-encode a seekable file

```bash
rx compress /var/log/audit-2026-03.zst --force --frame-size=1M -o /var/log/audit-2026-03-1m.zst
```

Without `--force`, a seekable `.zst` input is refused. With it, the
text is decompressed and encoded again with 1 MiB frames. `--force`
also lets the command overwrite an existing output.

### JSON wrapper

```bash
rx compress /var/log/audit-*.log --json > compress-report.json
```

Produces a `files[]` wrapper listing every encode outcome — one entry
per input, with `action`, `input`, `output`, `success`,
`compressed_size`, `decompressed_size`, `frame_count`,
`compression_ratio` and, when an index was built, `index`:

```json
{
  "files": [
    {
      "action": "compress",
      "compressed_size": 135,
      "compression_ratio": 3.48,
      "decompressed_size": 471,
      "frame_count": 1,
      "index": {
        "frame_count": 1,
        "line_count": 30
      },
      "input": "/var/log/small.log",
      "output": "/var/log/small.log.zst",
      "success": true
    }
  ]
}
```

The entries carry no `cli_command`; that member belongs to the HTTP
answers.

## How it works

### Native zstd encoding

`rx` uses `github.com/klauspost/compress/zstd` for encoding. The file
is read in frame-size chunks; each chunk becomes one independent zstd
frame. After all data frames, a single skippable frame holds the seek
table — a list of `(compressed_size, decompressed_size)` pairs, one
per frame.

Any decoder that understands zstd can read the file without knowing
about the seek table. Decoders that support the seekable extension
(like `rx samples`) parse the trailing frame and use it to skip to
arbitrary frames.

### Parallel encoding

With `--workers > 1`, `rx` encodes in batches:

- It reads `--workers` frames of text from the source, each running on
  to the end of the line it stopped in
- It compresses the frames of the batch in parallel, one goroutine and
  one encoder per frame
- It writes them in order, then reads the next batch

Only one batch is in memory at a time, whatever the size of the input.
Frame boundaries and their order do not depend on the worker count, so
the output is the same for any `--workers`. The seek table is computed
from the final frame layout.

### Output layout

```text
[zstd frame #0]  — first 4 MB of source, independently decompressable
[zstd frame #1]  — bytes 4M..8M of source
...
[zstd frame #N]  — last chunk (may be smaller than 4M)
[skippable frame] — seek table: [(c0_sz, d0_sz), (c1_sz, d1_sz), ...]
                    then the footer: frame count (4), descriptor (1), magic (4)
```

The skippable frame's magic number is part of the zstd spec; non-seekable
decoders ignore it. The seek table follows the zstd seekable format
specification (facebook/zstd, `contrib/seekable_format`): the footer ends
with the magic `0x8F92EAB1`, and the descriptor is 0 (no per-frame
checksums). rx-go up to v0.3.0 and rx-python wrote the footer as magic,
frame count, flags; `rx` still reads those files as seekable, and
rx-python reads the files `rx compress` writes now as plain zstd. See
[Compression](../concepts/compression.md#when-rx-trusts-a-seek-table).

### Performance characteristics

- **Encode throughput**: on a 16-core Mac with one worker, about
  1 GB/s at level 1, 690 MB/s at the default level, 500 MB/s at levels
  6-9 and 100 MB/s at levels 10-22.
- **Memory**: one frame buffer per worker. At `--frame-size=4M` and
  `--workers=8`, peak memory is roughly 100-200 MB.
- **Output size**: larger than monolithic zstd, because each frame
  restarts the compression context; how much depends on the frame size
  (see [frame size trade-offs](../concepts/compression.md#frame-size-trade-offs)).
- **Parallelism**: not linear. On the 465 MB log, `--workers=4` took
  the default level from 0.71 s with one worker to 0.29 s, and levels
  10-22 from 4.84 s to 1.71 s; see
  [Seekable zstd encoding](../performance.md#seekable-zstd-encoding).

## Tips and gotchas

!!! tip "Encode once, query forever"
    Seekable zstd makes sense when you'll search or sample the file
    repeatedly. For archive-and-forget storage, regular zstd at a
    higher level (`zstd -19`) saves more space.

!!! warning "Frame size affects seek granularity"
    Each frame is the smallest unit of random access. A 4 MiB frame
    means retrieving one line requires decompressing up to 4 MiB. For
    latency-sensitive query patterns, prefer smaller frames
    (`--frame-size=1M` or even `512K`).

!!! note "Four encoder settings, not 22 levels"
    `1`, `2`-`5`, `6`-`9` and `10`-`22` each map to one encoder
    setting. On the 465 MB log, `6`-`9` saved 7% of the size for 1.4×
    the time, and `10`-`22` another 3% for 5× the time of `6`-`9`.

!!! warning "Output file permissions"
    `--output-dir` creates missing directories with permissions
    `0750` (owner + group read/execute). Other users on the system
    cannot enter the directory unless they share the group. Set
    permissions manually after compression if you need wider access.

!!! note "A compressed input costs its decompression"
    `rx compress file.gz` decompresses the whole file once, on one
    core, before the frames reach the encoder. xz decompression in
    particular is slower than the encoder; expect the decompressor's
    speed, not the encoder's, for such inputs.

## See also

- [concepts/compression](../concepts/compression.md) — supported formats, seekable-zstd details
- [`rx samples`](samples.md) — random-access reads on compressed files
- [`rx index`](line-index.md) — build a line index after compression
- [api/endpoints/compress](../api/endpoints/compress.md) — compression over HTTP

## The index it builds

With `--build-index` (the default) the `.zst` is indexed as soon as it is
written, and the JSON reports what was built:

```json
"index": { "line_count": 50000, "frame_count": 38 }
```

The index is a frame table: which lines each zstd frame holds. That is
what lets `rx samples big.log.zst --lines=25000` decompress one frame
rather than the whole stream, and it is written to the shared cache under
`~/.cache/rx/indexes/`. rx-python uses the same directory but another
index format version, so each backend treats the other's index as absent
and builds its own.

A failure to index is reported as `index_error` and does not fail the
command: the compressed file is correct and usable, and `rx index` can
build the index later.

`--no-index` writes no index and reports neither key.
