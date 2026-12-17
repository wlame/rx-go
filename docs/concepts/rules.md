# Rules

A **rule** is a condition over the findings of several
[signatures](signatures.md), applied to one file at a time. For each
file it answers yes or no, and on yes it names the finding that made
each part of the condition true. The file is scanned once for the
signatures the condition names; the condition itself reads no text.

## A first example

`logs/app.log`:

```text
2026-03-02 09:00:01 INFO scheduler started
2026-03-02 09:00:05 ERROR worker 7: cannot allocate memory
2026-03-02 09:12:40 INFO job nightly-export started
2026-03-02 09:41:10 ERROR write /data/export.csv: no space left on device
2026-03-02 09:41:11 INFO job nightly-export failed
```

"A full disk at most an hour after an out-of-memory error", with the
built-in signatures `out-of-memory` and `disk-full`:

```console
$ rx --rule='[out-of-memory, ..1h, disk-full]' logs/app.log
Request ID: 01a28d58-4803-7d8a-92a5-66289af85efe
Path: logs/app.log
Time: 0.001s

Rule 'SEQUENCE(out-of-memory, ..1h, disk-full)': 1 of 1 file

logs/app.log  yes
  1  out-of-memory  line 2  offset 43   2026-03-02 09:00:05
  2  disk-full      line 4  offset 154  2026-03-02 09:41:10
$ echo $?
0
```

`[ ]` is the short form of `SEQUENCE`; rx prints every condition in
its canonical form, with words and round brackets. Each numbered line
is one term of the condition: the signature found, its line, the byte
offset of that line and, since the condition compares times, the time
the log writes there. The examples below leave out the header lines.

## Operands

An operand is a selection word, read as
[`--signatures`](signatures.md#selection) reads it:

| Written | Names |
|---|---|
| `disk-full` | the signature with that id; else the group of that name; else the tag |
| `group:system` | only a group |
| `tag:pii` | only a tag |

A group or a tag stands for "a finding of any of its signatures", and
the answer names the signature that was found:

```console
$ rx --rule='[group:system, 1.., error-line]' logs/app.log

Rule 'SEQUENCE(group:system, 1.., error-line)': 1 of 1 file

logs/app.log  yes
  1  out-of-memory  line 2  offset 43
  2  error-line     line 4  offset 154
```

Operands are read without case and printed in lower case. Every
operand must name an active signature: an unknown word, a disabled
signature, a group or tag with no active signature, and the id of a
rule are refused before any file is read. Three words of
`--signatures` are refused in a condition, because each stands for a
whole set or for a removal, and a condition names what it looks for:

| Word | rx answers |
|---|---|
| `all` | `ALL is written ALL OF (a, b, ...)` |
| `default` | `default is a selection word; a condition names signatures, groups and tags` |
| `-error-line` | `-error-line is not a signature, group or tag name; a condition leaves a signature out with AND NOT` |

The words `and`, `or`, `not`, `of`, `sequence`, `within`, `count`,
`one`, `by`, `start` and `end` (with `all` and `default`) are
reserved: a signature file that uses one as an id, a group name or a
tag is refused there (`id "count" is reserved: all, default, and, or,
not, of, sequence, within, count, one, by, start and end are words of
selections and rule conditions`). `BY` is kept for a later version and
is refused in a condition today; `START` and `END` are the
[markers of the start and the end of the file](#the-start-and-the-end-of-the-file).

## AND, OR, NOT

| Meaning | Spellings | Binds |
|---|---|---|
| not | `NOT`, `!`, `¬` | tightest |
| and | `AND`, `&`, `&&`, `∧` | |
| or | `OR`, `|`, `||`, `∨` | loosest |

The words are read in any case (`and`, `And`). Round brackets group:
`a OR b AND c` is `a OR (b AND c)`; write `(a OR b) AND c` for the
other reading.

`AND`, `OR` and `NOT` speak about the whole file: a bare operand is true
when the file holds at least one finding of it, wherever it is.
`a AND b` says nothing about where `a` and `b` are; the
[functions](#functions) do.

`NOT x` means "the file has no finding of `x`". A condition that would
be true for a file with no findings at all is refused, because it would
answer yes for every empty or unrelated file. rx checks it by setting
every operand and function to false:

| Condition | With nothing found | |
|---|---|---|
| `job-failed AND NOT job-retried` | false | accepted |
| `NOT error-line` | true | refused |
| `error-line OR NOT disk-full` | true | refused |
| `NOT (out-of-memory OR disk-full)` | true | refused |

```console
$ rx --rule='error-line OR NOT disk-full' logs/app.log
Error: --rule=error-line OR NOT disk-full: the condition is true for a file with no findings at all: put NOT beside a term that must be found, as in a AND NOT b
  error-line OR NOT disk-full
                ^^^^^^^^^^^^^
$ echo $?
2
```

## Functions

A function speaks about positions in the file. Its arguments are
**terms**: one operand, or a bracketed `OR` of operands, as
`(out-of-memory | job-failed)`. Functions do not nest. Inside a
function a word that starts with a digit is read as a number or a
distance, so a signature whose id starts with a digit is written in
round brackets there: `[(404-error), ..5, error-line]`.

| Function | Short form | True when |
|---|---|---|
| `SEQUENCE(a, R1, b, R2, c)` | `[a, R1, b, R2, c]` | findings of `a`, `b`, `c` come in this order, each step inside its range |
| `WITHIN(a, b, c, R)` | `{a, b, c, R}` | findings of `a`, `b` and `c` lie inside one window `R`, in any order |
| `COUNT(a, N, W)` | | at least `N` findings of `a` lie inside one window `W`; without `W`, in the whole file |
| `K OF (a, b, c)` | | at least `K` of the terms have a finding in the file |
| `ALL OF (a, b, c)` | | every term has a finding in the file |
| `ONE OF (a, b, c)` | | at least one term has a finding in the file |

Each kind of bracket has one meaning: `( )` groups (and holds the
arguments of a function written by name), `[ ]` is `SEQUENCE`, `{ }`
is `WITHIN`. Distances and ranges are described
[below](#distances-and-ranges).

### SEQUENCE

Findings of the terms in the written order, the next one after the
previous one. A range between two terms bounds that step; a step
without a range may be any distance. A range after the last term is
**the bound on the whole match**, from the first term to the last
(the [markers](#the-start-and-the-end-of-the-file) `START` and `END`
included when they are written): `[a, b, a, ..1h]` asks for the three
findings within one hour. It takes one end only, `..1h` or `10..`; a
range with both ends there, `[a, b, 10..50]`, is refused, since it
would have to be decided by trying combinations. `SEQUENCE` needs at
least two terms, or one term and a marker.

`logs/worker.log`:

```text
2026-03-02 10:00:00 INFO worker started
2026-03-02 10:00:02 INFO handling request 17
Traceback (most recent call last):
  File "/srv/app/worker.py", line 41, in handle
    total = parse(payload)
ValueError: invalid literal for int() with base 10: 'x'
2026-03-02 10:00:03 INFO request 17 dropped
2026-03-02 10:00:04 ERROR request 17 failed
```

```console
$ rx --rule='[python-traceback, ..2, error-line]' logs/worker.log

Rule 'SEQUENCE(python-traceback, ..2, error-line)': 1 of 1 file

logs/worker.log  yes
  1  python-traceback  lines 3-6  offset 85
  2  error-line        line 8     offset 295
$ rx --rule='[python-traceback, ..1, error-line]' logs/worker.log

Rule 'SEQUENCE(python-traceback, ..1, error-line)': 0 of 1 file (1 no)
$ echo $?
8
```

The traceback is a block finding on lines 3 to 6. A line distance runs
from the end of the earlier finding to the start of the later one, so
the error line is 2 lines after it, whatever the traceback's length.

### WITHIN

Findings of every term inside one window, in any order: the window is
the largest distance between two of them. `WITHIN` needs at least two
terms and a range. A range with a lower end, `{a, b, 2..3}`, asks for a
window of at least 2 and at most 3.

`logs/conn.log`:

```text
2026-03-02 11:00:00 INFO pool open
2026-03-02 11:00:10 WARN upstream: connection refused
2026-03-02 11:00:12 WARN upstream: connection refused
2026-03-02 11:00:13 ERROR request 9 timed out
2026-03-02 11:00:15 WARN upstream: connection refused
2026-03-02 11:05:00 INFO pool closed
```

```console
$ rx --rule='{error-line, connection-failure, 3}' logs/conn.log

Rule 'WITHIN(error-line, connection-failure, ..3)': 1 of 1 file

logs/conn.log  yes
  1  error-line          line 4  offset 143
  2  connection-failure  line 2  offset 35
$ rx --rule='{connection-failure, error-line, 3}' logs/conn.log

Rule 'WITHIN(connection-failure, error-line, ..3)': 1 of 1 file

logs/conn.log  yes
  1  connection-failure  line 2  offset 35
  2  error-line          line 4  offset 143
```

Both orders give the same answer; the terms are listed in the order the
condition writes them.

### COUNT

`COUNT(a, N)` is true when the file holds at least `N` findings of `a`;
the count includes findings past the [cap](#which-match-is-reported),
so it is exact. `COUNT(a, N, W)` asks for `N` findings inside one window
`W`, which is one distance (lines, bytes or time), not a range. The
answer names the first finding of the window.

```console
$ rx --rule='COUNT(connection-failure, 3, 10s)' logs/conn.log

Rule 'COUNT(connection-failure, 3, 10s)': 1 of 1 file

logs/conn.log  yes
  1  connection-failure  line 2  offset 35  2026-03-02 11:00:10
$ rx --rule='COUNT(connection-failure, 3, 4s)' logs/conn.log

Rule 'COUNT(connection-failure, 3, 4s)': 0 of 1 file (1 no)
```

The three refusals are at 11:00:10, 11:00:12 and 11:00:15: 5 seconds
from the first to the last.

### K OF, ALL OF, ONE OF

At least `K` of the listed terms have a finding somewhere in the file,
like an `AND` that needs only `K` of its parts. `ALL OF` is every term,
`ONE OF` at least one. `K` runs from 1 to the number of terms. The
answer names the first finding of each of the first `K` terms that have
one.

```console
$ rx --rule='2 OF (out-of-memory, error-line, connection-failure)' logs/conn.log

Rule '2 OF (out-of-memory, error-line, connection-failure)': 1 of 1 file

logs/conn.log  yes
  2  error-line          line 4  offset 143
  3  connection-failure  line 2  offset 35
```

## Distances and ranges

| Written | Unit | Examples |
|---|---|---|
| a bare number | lines | `0`, `50`, `1234` |
| a number and `B`, `KB`, `MB` or `GB` | bytes of text (1 KB = 1024 B) | `512B`, `18KB`, `1MB` |
| a number and `ms`, `s`, `m`, `h` or `d` | time, in whole milliseconds, at most `3650d` | `500ms`, `20m`, `1h30m`, `1d` |

- A range is `A..B` (from A to B), `A..` (at least A) or `..B` (at most
  B); both ends count one unit. **A bare distance `N` means at most
  `N`**: `[a, 5, b]` is `[a, ..5, b]`.
- Bytes need the `B`: `18K` is refused with `18K: write 18KB for bytes`,
  and `1M` adds that `1m`, in lower case, is minutes.
- A time finer than a millisecond is refused (`0.1ms is not a whole
  number of milliseconds`).
- A distance in **lines or bytes** runs from the end of the earlier
  finding to the start of the later one. In lines: 0 when they overlap
  or share a line, 1 when the later one starts on the next line. In
  bytes: the text between them, from the end of the earlier finding's
  last line (its newline included) to the start of the later finding's
  first line, so 0 for the next line and for a shared line.
- A distance in **time** runs from the first line of one finding to the
  first line of the other: a block has no other time.

In the traceback example above, the block ends on line 6 and the error
line is line 8: the distance is 2, so `..2` holds and `..1` does not. A
50-line block and a finding on its 30th line are at distance 0. In
`logs/app.log`, the out-of-memory line ends at byte 102 and the
disk-full line starts at byte 154:

```console
$ rx --rule='[out-of-memory, ..52B, disk-full]' logs/app.log

Rule 'SEQUENCE(out-of-memory, ..52B, disk-full)': 1 of 1 file

logs/app.log  yes
  1  out-of-memory  line 2  offset 43
  2  disk-full      line 4  offset 154
$ rx --rule='[out-of-memory, ..51B, disk-full]' logs/app.log

Rule 'SEQUENCE(out-of-memory, ..51B, disk-full)': 0 of 1 file (1 no)
```

## Time

A condition that holds a time distance reads times by itself, as
[`--time`](signatures.md#times-on-request) does: the matches of `-e`
and the findings of `--signatures` carry their times too, and the
answer's `cli_command` ends with `--time`.

- **A file without timestamps is an error for that file.** When the head
  of a file has no timestamp format rx knows, a condition with a time
  distance cannot be evaluated there, whatever else it holds:
  `aws-access-key OR {a, b, 1h}` is an error on such a file even when
  the key is found. The other files of the run are still evaluated.
- **A finding without a time takes no part** in a time distance: a
  finding before the first stamped line, or with no stamped line within
  `RX_TIMESTAMP_LOOKBACK_KB` before it. The answer counts such findings.
- **A step back in time counts as 0.** A finding's time, for a time
  distance, is the largest time among the findings of the function's own
  terms up to it, in file order. A log whose clock steps back cannot make
  a distance negative. Only the function's own terms count, not every
  line of the file: a third term inside the function can change the
  answer ([an example](#things-that-may-surprise)).

The directory `srv/` holds `app.log` (the first example), `db.log`,
whose full disk comes before its out-of-memory line, and `notes.txt`,
which has no timestamps:

```console
$ rx --rule='[out-of-memory, ..1h, disk-full]' srv/

Rule 'SEQUENCE(out-of-memory, ..1h, disk-full)': 1 of 3 files (1 no, 1 error)

srv/app.log  yes
  1  out-of-memory  line 2  offset 43   2026-03-02 09:00:05
  2  disk-full      line 4  offset 154  2026-03-02 09:41:10
srv/notes.txt  error: the file has no timestamps, and the rule compares times
$ echo $?
1
```

The same run with `--json` holds every file's answer (an excerpt):

```json
{
  "rules": {
    "SEQUENCE(out-of-memory, ..1h, disk-full)": {
      "id": null,
      "condition": "SEQUENCE(out-of-memory, ..1h, disk-full)",
      "signatures": ["disk-full", "out-of-memory"],
      "needs_times": true,
      "level": null,
      "name": null
    }
  },
  "rule_results": [
    {
      "rule": "SEQUENCE(out-of-memory, ..1h, disk-full)",
      "file": "f1",
      "matched": true,
      "complete": true,
      "untimed_findings": 0,
      "matches": [
        {
          "terms": [
            {"term": 1, "operand": "out-of-memory", "signature": "out-of-memory",
             "start_line": 2, "end_line": 2, "start_offset": 43, "end_offset": 102,
             "time_ms": 1772442005000},
            {"term": 2, "operand": "disk-full", "signature": "disk-full",
             "start_line": 4, "end_line": 4, "start_offset": 154, "end_offset": 228,
             "time_ms": 1772444470000}
          ]
        }
      ],
      "error": null
    },
    {"rule": "SEQUENCE(out-of-memory, ..1h, disk-full)", "file": "f2", "matched": false,
     "complete": true, "untimed_findings": 0, "matches": [], "error": null},
    {"rule": "SEQUENCE(out-of-memory, ..1h, disk-full)", "file": "f3", "matched": false,
     "complete": true, "untimed_findings": 0, "matches": [],
     "error": {"code": "no_timestamps",
               "message": "the file has no timestamps, and the rule compares times"}}
  ],
  "cli_command": "rx trace srv/ --rule='SEQUENCE(out-of-memory, ..1h, disk-full)' --time"
}
```

`logs/early.log` has an out-of-memory line before its first timestamp:

```text
boot: out of memory while loading modules
2026-03-02 12:00:00 INFO system up
2026-03-02 12:10:00 ERROR worker 3: cannot allocate memory
2026-03-02 12:20:00 ERROR write /data/a.csv: no space left on device
```

```console
$ rx --rule='[out-of-memory, 1m.., disk-full]' logs/early.log

Rule 'SEQUENCE(out-of-memory, 1m.., disk-full)': 1 of 1 file

logs/early.log  yes  (1 finding without a time took no part)
  1  out-of-memory  line 3  offset 77   2026-03-02 12:10:00
  2  disk-full      line 4  offset 136  2026-03-02 12:20:00
```

`logs/clock.log` steps back two minutes after its first line:

```text
2026-03-02 12:00:00 ERROR worker 3: cannot allocate memory
2026-03-02 11:58:00 INFO clock stepped back
2026-03-02 11:58:30 ERROR write /data/a.csv: no space left on device
```

```console
$ rx --rule='[out-of-memory, ..1m, disk-full]' logs/clock.log

Rule 'SEQUENCE(out-of-memory, ..1m, disk-full)': 1 of 1 file

logs/clock.log  yes
  1  out-of-memory  line 1  offset 0    2026-03-02 12:00:00
  2  disk-full      line 3  offset 103  2026-03-02 11:58:30
```

The disk-full line counts as 12:00:00, the largest time so far, so the
step is 0 and `..1m` holds; `1m..` would not.

## The start and the end of the file

`START` and `END` mark the start and the end of the file. A `SEQUENCE`
may hold `START` as its first term and `END` as its last, beside its
signature terms, so a condition can say how far a finding lies from
either end:

| Condition | True when |
|---|---|
| `[START, ..49, python-traceback]` | a traceback starts in the first 50 lines |
| `[START, 1h.., error-line]` | an error line comes at least an hour after the log starts |
| `[out-of-memory, 100MB.., END]` | an out-of-memory error lies at least 100 MB before the end of the file |
| `[START, ..10m, a, ..5, b]` | `a` within 10 minutes of the start, then `b` within 5 lines of it |

A marker is a point of the file, not a finding: `START` is where line
1 starts, `END` is where the text ends. Distances to them follow the
rule between two findings, from the end of the earlier to the start of
the later:

| From, to | Lines | Bytes | Time |
|---|---|---|---|
| `START` to a finding | its first line − 1 | its start offset | its time − the file's first time |
| a finding to `END` | the lines after its last line | the bytes after its end | the file's last time − its time |

A finding on line 1 is 0 lines from `START`, one on line 50 is 49, so
**"the first 50 lines" is `..49`**; `[START, ..50, x]` also holds a
finding that starts on line 51, as the next line after a finding is 1
line from it. A finding on the last line is 0 lines and 0 bytes from
`END`, also when the text ends without a line break.

In `logs/worker.log` (the [SEQUENCE](#sequence) example) the traceback
starts on line 3:

```console
$ rx --rule='[START, ..49, python-traceback]' logs/worker.log

Rule 'SEQUENCE(START, ..49, python-traceback)': 1 of 1 file

logs/worker.log  yes
  1  python-traceback  lines 3-6  offset 85
$ rx --rule='[START, ..1, python-traceback]' logs/worker.log

Rule 'SEQUENCE(START, ..1, python-traceback)': 0 of 1 file (1 no)
```

In `logs/app.log` (the [first example](#a-first-example), 5 lines) the
out-of-memory line is line 2 and the full disk line 4; the last line is
51 bytes long:

```console
$ rx --rule='[out-of-memory, 3.., END]' logs/app.log

Rule 'SEQUENCE(out-of-memory, 3.., END)': 1 of 1 file

logs/app.log  yes
  1  out-of-memory  line 2  offset 43
$ rx --rule='[disk-full, ..51B, END]' logs/app.log

Rule 'SEQUENCE(disk-full, ..51B, END)': 1 of 1 file

logs/app.log  yes
  1  disk-full  line 4  offset 154
$ rx --rule='[disk-full, ..0, END]' logs/app.log

Rule 'SEQUENCE(disk-full, ..0, END)': 0 of 1 file (1 no)
```

- **A marker binds nothing.** The answer lists the signature terms
  only, numbered as without the markers: in `x AND [START, a, b]`, `a`
  is term 2.
- **A `SEQUENCE` needs a signature term besides its markers**:
  `[START, a]` and `[a, END]` are taken, `[START, END]` and
  `[START, ..5]` are refused. A marker counts as no finding in the
  negation check: `[START, ..10, a]` is false on a file without `a`,
  and `NOT [START, ..10, a]` alone is refused as any condition true on
  an empty file.
- **Where a marker stands.** `START` only first in a `SEQUENCE`, `END`
  only last. Anywhere else, in `WITHIN`, `COUNT`, `K OF`, a bracketed
  `OR`, at the level of `AND` and `OR`, `END` first or `START` last, it
  is refused before any file is read:
  `START marks the start of the file and stands only first in SEQUENCE, as [START, ..1h, a]`.
- **The bound on the whole match** counts from the first term to the
  last, markers included: `[START, a, b, ..1h]` is `b` within an hour
  of the start, `[a, b, END, 10MB..]` is `a` at least 10 MB before the
  end.
- **Lines and bytes** to `END` count in the text the findings describe:
  the scan records where its text ended. A file that grew since its
  scan is scanned again (the findings cache checks the file), so `END`
  moves with the file.
- **Under the cap** a marker is exact: it adds nothing that may change,
  and an answer's `complete` is as it would be without the marker.

### Time to a marker

The file's **first time** is the time of its first stamped line, the
**last time** that of its last stamped line, read as
[`rx time-range`](../cli/time-range.md) reads them: from the file's
index when it has one, else from the head of the text and, for `END`,
by reading back from the end of a plain or seekable zstd text (up to
16 MiB). Lines and bytes to a marker read no time.

```console
$ rx --rule='[START, 30m.., disk-full]' logs/app.log

Rule 'SEQUENCE(START, 30m.., disk-full)': 1 of 1 file

logs/app.log  yes
  1  disk-full  line 4  offset 154  2026-03-02 09:41:10
$ rx --rule='[out-of-memory, 40m.., END]' logs/app.log

Rule 'SEQUENCE(out-of-memory, 40m.., END)': 1 of 1 file

logs/app.log  yes
  1  out-of-memory  line 2  offset 43  2026-03-02 09:00:05
$ rx --rule='[out-of-memory, 42m.., END]' logs/app.log

Rule 'SEQUENCE(out-of-memory, 42m.., END)': 0 of 1 file (1 no)
```

The log starts at 09:00:01 and ends at 09:41:11: the full disk comes
41 minutes after the start, the out-of-memory error 41 minutes before
the end.

- **A file that cannot give the time** a condition needs is an error
  for that file (`no_last_time`, `no_first_time` in `--json`), whatever
  else the condition holds, as a file without timestamps is. A gzip,
  bzip2, xz or plain zstd file, or a systemd journal, has no last time
  without an index, nor has a file whose last stamped line lies more
  than 16 MiB before its end. Index it (`rx index` skips a file below
  `RX_LARGE_FILE_MB`, so give `--threshold=0` for a small one) and the
  answer is the one an uncompressed copy gives:

    ```console
    $ rx --rule='[out-of-memory, 40m.., END]' logs/app.log.gz

    Rule 'SEQUENCE(out-of-memory, 40m.., END)': 0 of 1 file (1 error)

    logs/app.log.gz  error: the rule compares times up to END, and the file's last time is not known without an index: rx index --threshold=0 FILE builds one
    $ echo $?
    1
    $ rx index --threshold=0 logs/app.log.gz
    Indexed 1 files in 0.0s
      /srv/logs/app.log.gz: 5 lines, 184.00 B
    $ rx --rule='[out-of-memory, 40m.., END]' logs/app.log.gz

    Rule 'SEQUENCE(out-of-memory, 40m.., END)': 1 of 1 file

    logs/app.log.gz  yes
      1  out-of-memory  line 2  offset 43  2026-03-02 09:00:05
    ```

- **A step back in time.** Times are levelled over the function's own
  terms ([above](#time)), and `START` takes part: its time comes before
  every finding, so no time is levelled below the file's first time.
  `END`'s time is the last line's as written; when the clock stepped
  back near the end, a finding levelled past it is 0 from `END`.

## Which match is reported

When several sets of findings make a condition true, rx reports the
**first**: the earliest finding of the first term that can start a
match, then the earliest finding of each next term that keeps the match
possible. Lines appended to a log never change it, so the answer is
stable while the file grows.

The **bound terms** are the terms that made the condition true: every
operand and function that is true and not under `NOT`, every true
branch of a true `OR`, in the condition's written order. A term under
`NOT` is never bound. Terms are numbered from 1 across the whole
condition, the same numbers in the human output and in `--json`.

A scan keeps at most `RX_FINDINGS_MAX_PER_SIGNATURE` findings of a
signature per file (10,000 by default). A yes found among the kept
findings is right; a no, and an answer under `NOT`, may change with the
findings past the cap. Such an answer has `complete: false` in
`--json`, and the human output lists the file with a note:

```console
$ RX_FINDINGS_MAX_PER_SIGNATURE=100 rx --rule='[error-line, connection-failure]' capped/pool.log

Rule 'SEQUENCE(error-line, connection-failure)': 0 of 1 file (1 no)

capped/pool.log  no  (may change: a signature reached the cap of kept findings)
```

`capped/pool.log` holds 150 connection refusals, then the error line,
then one more refusal: with the default cap the answer is yes.

## Quoting

**In the shell**, put the condition in single quotes. `!`, `&`, `|`,
`(`, `[` and `{` are shell syntax. Unquoted, bash and zsh expand
`--rule={a,b,1h}` into three flags, `--rule=a --rule=b --rule=1h`, and
rx points at the piece that cannot stand alone:

```console
$ rx --rule={out-of-memory,disk-full,1h} logs/app.log
Error: --rule=1h: 1h is a distance: was the condition quoted?
```

An unquoted `[ ]` is a file pattern: zsh stops with `no matches found`,
and bash passes it on only while no file matches it.

**In YAML**, quote the condition too. Unquoted, `[a, ..1h, b]` is a YAML
list and `{a, b, 1h}` a YAML mapping, and a plain value may not start
with `!`, `&` or `|`. A file `team.yml` in the signature directory
`yaml-demo/`:

```yaml
rules:
  - id: as-list
    name: A list
    description: Unquoted brackets.
    condition: [out-of-memory, ..1h, disk-full]
  - id: as-map
    name: A mapping
    description: Unquoted braces.
    condition: {out-of-memory, disk-full, 1h}
```

```console
$ RX_SIGNATURES_PATH=yaml-demo rx signatures check
yaml-demo/team.yml:5: as-list: error: condition is a list in YAML: put it in quotes, or write SEQUENCE(...)
yaml-demo/team.yml:9: as-map: error: condition is a mapping in YAML: put it in quotes, or write WITHIN(...)
examples: checked
1 file, 0 signatures, 0 rules: 2 errors, 0 warnings
Error: The signature files have 2 errors
```

A condition that starts with `!` unquoted is read as a YAML tag:
`!error-line` leaves nothing after the tag (`condition is empty`), and
`!(a | b)` does not read at all (`YAML syntax error: did not find
expected alphabetic or numeric character; the whole file is refused`).
A condition written with words and round brackets needs no quotes in
YAML.

**The canonical form** is words and round brackets, operands in lower
case, `..N` for a bare distance: `{error-line, connection-failure, 3}`
prints `WITHIN(error-line, connection-failure, ..3)` and `..1h30m`
prints `..90m`. rx prints it in the
rule block's count line (for a condition given inline), in
`rx signatures` and `rx signatures show`, in the `rules` member of
`--json` and in `cli_command`. An error repeats the condition as you
wrote it, with a caret under the place.

## Where a rule lives

**In a signature file**, under the top-level key `rules:`, with an id
and the descriptive fields of a signature. The fields, the load checks
and the examples are described in
[Signatures: rules](signatures.md#rules).

```yaml
rules:
  - id: oom-then-disk
    name: Out of memory, then a full disk
    level: high
    description: The disk fills within an hour of an out-of-memory kill.
    condition: '[out-of-memory, ..1h, disk-full]'
```

`rx --rule=oom-then-disk logs/` then runs it by its id, and
[`rx signatures`](../cli/signatures.md) lists, shows and checks it.

**On the command line**, `--rule='CONDITION'` runs a condition for one
run; repeat the flag for several rules. [`rx trace`](../cli/trace.md#rules)
describes the flag, the human output and the JSON members.

Exit codes of a run with `--rule`:

| Code | When |
|---|---|
| 0 | at least one rule matched at least one file |
| 8 | every rule was evaluated on every file, and none matched |
| 1 | a file could not be evaluated (a time rule on a file without timestamps, a file whose scan failed); the other files are still evaluated and reported |

A refused condition is 2, before any file is read.

## Things that may surprise

- **Two findings on one line, in a `SEQUENCE`.** A `SEQUENCE` puts its
  findings in the order of the file. Two findings that start on the same
  line stand in the order of the catalogue, the order in which
  `rx signatures` lists the signatures: the built-ins first, then your
  files in load order, each in written order. So on one file `[a, b]`
  can be yes while `[b, a]` is no. `WITHIN` has no order: `{a, b, 0}` is
  yes both ways. `logs/oom.log` holds one line, which both `error-line`
  and `out-of-memory` find; `rx signatures` lists `error-line` first:

  ```text
  2026-03-02 09:00:05 ERROR worker 3: cannot allocate memory
  ```

  | Condition | Answer |
  |---|---|
  | `[error-line, out-of-memory]` | yes |
  | `[out-of-memory, error-line]` | no |
  | `{out-of-memory, error-line, 0}` | yes |
  | `{error-line, out-of-memory, 0}` | yes |

  The same holds for your own signatures: for the line
  `ERROR job nightly-export failed: no space left on device`,
  `[disk-full, job-failed]` is yes and `[job-failed, disk-full]` is no:
  `disk-full` is a built-in, so it comes before your `job-failed`. To ask
  "both on one line, in any order", use `{a, b, 0}`.
- **Each function finds its own findings.** `{a, b, 50} AND
  [a, 20.., b]` does not mean "between 20 and 50 lines apart": the two
  functions may use different findings of `a` and `b`. One function with
  a range says it: `[a, 20..50, b]`.
- **A step back in time is levelled inside one function only.** For a
  time distance, a finding counts as the largest time among the findings
  of the same function's terms up to it ([Time](#time)), not as the
  largest time of every line of the file. So a signature you add as a
  term inside the function can change the answer, and the same signature
  outside it cannot. `logs/stepback.log` starts with a line at 12:00:00
  and then steps back:

  ```text
  2026-03-02 12:00:00 ERROR connect to db-1:5432 failed: connection refused
  2026-03-02 11:58:00 ERROR worker 3: cannot allocate memory
  2026-03-02 11:58:50 ERROR write /data/a.csv: no space left on device
  ```

  | Condition | Answer | Why |
  |---|---|---|
  | `[out-of-memory, 30s.., disk-full]` | yes | 11:58:00 to 11:58:50 is 50 seconds; the 12:00:00 line is no term of the function |
  | `[connection-failure, out-of-memory, 30s.., disk-full]` | no | the 12:00:00 finding is a term now: both later findings count as 12:00:00, a step of 0 |
  | `connection-failure AND [out-of-memory, 30s.., disk-full]` | yes | `connection-failure` stands outside the function and does not level its times |
- **With a capped signature, the first match can differ** from the first
  over every finding, while `complete` stays true: a yes is right, but
  an earlier match may lie among the findings past the cap.
- **A file that answers `no` is counted, not listed**, as `grep -l`
  lists only matching files: `0 of 1 file (1 no)`. A `no` that may change
  is listed with its note; `--json` holds every file's answer.
- **Terms are numbered across the whole condition**, bare operands at
  the boolean level included, and a bracketed `OR` is one term. In
  `2 OF (out-of-memory, error-line, connection-failure)` the bound terms
  are 2 and 3.

## Limits and what is not there yet

| Limit | Value |
|---|---|
| condition text | 4,096 bytes |
| terms in one function | 64 |
| brackets and `NOT` nested | 64 levels |
| rules in all signature files | 1,000 |

Not in this version:

- a function for absence ("a, and no b within 5 minutes after it");
- a relation between files, or over the parts of a log chain: a rule is
  evaluated on each file alone;
- a rule as an operand of another rule;
- `--rule` over HTTP, in the viewer and in `rx scan`: rules run from
  `rx` and `rx trace`, and `GET /v1/signatures` lists them.

## See also

- [Signatures](signatures.md): the signature model, and the `rules:` key.
- [`rx trace`](../cli/trace.md#rules): `--rule`, its output and its JSON members.
- [`rx signatures`](../cli/signatures.md): listing, showing and checking rules.
