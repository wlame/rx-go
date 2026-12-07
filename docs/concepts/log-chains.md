# Log chains

Rotation tools split one log into many files: `syslog`, `syslog.1`,
`syslog.2.gz`, or `gate.log-20261001.gz`. A person reading the log wants
one thing to scroll, search and jump in by line or by time. A **log
chain** is that thing: the files of one rotated log in one directory,
ordered by time and numbered as one text, read and searched through the
usual rx code for each file.

```bash
rx logs list /var/log
rx logs show /var/log/syslog
rx logs samples /var/log/syslog --timestamps=2026-10-02T23:59:50..2026-10-03T00:00:10
rx logs trace 'Accepted publickey' /var/log
```

The commands are [`rx logs`](../cli/logs.md); the routes are under
[`/v1/logs`](../api/index.md#endpoint-summary). Both call the same code
and give the same answers.

**The rule every chain answer keeps:** a chain answers as the
concatenation of its parts. Decompress the parts in the chain's order
into one file, adding a line break after a part that does not end with
one, and every line number, line, time and match rx gives for the chain
is the one it gives for that file, apart from saying which part each
line comes from. Line `G` of the chain is line `G − global_start + 1`
of its part, where a part's `global_start` is 1 plus the line counts of
the parts before it. And an answer is the same before and after the
parts are indexed, apart from a number that is `-1` ("not known") in
one of them.

## Words

| Word | Meaning |
|---|---|
| chain | The files of one rotated log in one directory, ordered by time |
| part | One file of a chain |
| active part | The part whose name has no number or date (`syslog`): the file a program still writes. It may be absent, and it is the only part that may grow |
| frozen part | Every part but the active one |
| chain name | The active part's file name, whether that file exists or not: `syslog`, `app.log` |
| handle | The chain's directory joined with its name, written as a path: `/var/log/syslog`. Commands and routes name a chain by its handle |
| key | The number or date in a part's name (`3`, `20261001`). It gives the order before the times are known, and finds missing numbers |
| global line | A line's number in the chain: the line counts of the parts before it plus its line in its part |
| local line | A line's number in its part, as [`rx samples`](../cli/samples.md) numbers the part on its own |
| fingerprint | 16 hex digits that change when the chain's files change (see [Live logs](#live-logs)) |

## Which files form a chain

Membership comes from the names in one directory listing alone; no
file's text decides it, beyond the check that a file is text.

### Name templates

A file is a rotated part when its name has the shape of one of these
templates. They are tried in this order, and the first that matches the
name wins.

| Template | Shape | Chain name | Key | Newest part | Needs the active file |
|---|---|---|---|---|---|
| `numbered` | `{name}.{N}`, N of 1 to 5 digits | `{name}` | number | lowest number | no |
| `dated` | `{name}{sep}{DATE}`, optionally followed by `{sep}{digits}` | `{name}` | date | latest date | no |
| `dated-ext` | `{stem}{sep}{DATE}`, optionally followed by `{sep}{N}`, then `.{ext}` | `{stem}.{ext}` | date | latest date | no |
| `numbered-ext` | `{stem}{sep}{N}.{ext}`, N of 1 to 5 digits | `{stem}.{ext}` | number | lowest number | yes |
| `journal` | `{name}@{id}-{seqnum}-{time}.journal` | `{name}.journal` | head time | latest head time | no |

- `sep` is `.`, `-` or `_`.
- `ext` is a letter followed by up to seven letters or digits.
- `DATE` is `yyyymmdd`; `yyyymmddhh` (a 10-digit number that is no valid
  date and hour is read as epoch seconds); `yyyymmdd` followed by `-`,
  `T` or `_` and `HHMMSS`; or `yyyy-mm-dd`, optionally followed by `_`
  or `T` and `HH`, `HH-MM`, `HHMM`, `HH-MM-SS`, `HHMMSS` or
  `HH-MM-SS.mmm`.
- A compression suffix (`.gz`, `.bz2`, `.xz`, `.zst`) may end every
  shape. It is not part of the generation: `syslog.2` and `syslog.2.gz`
  are one generation in two encodings.
- A name is matched as the text it is. Spaces, brackets, unicode and
  regular-expression characters in it are only characters.
- `dated-ext` is tried before `numbered-ext`: `app-2026-10-01.3.log` has
  both shapes, and its date names it.
- `numbered-ext` parts count only when the active file `{stem}.{ext}`
  exists, so `node-1.log` and `node-2.log` alone are no chain.
- `journal` is the name systemd-journald gives a journal it archived:
  `id` is the counter that numbered its entries (32 hex digits),
  `seqnum` the sequence number of its first entry and `time` that
  entry's time in microseconds since the epoch (16 hex digits each), in
  lowercase. The key is `time`. It takes no compression suffix (a gzip
  copy of a journal is not text), and journald's name for a journal it
  disposed of, `{name}@{time}-{random}.journal~`, matches no template.

Some names and what the templates make of them:

| Name | Template | Chain name | Key | Key kind |
|---|---|---|---|---|
| `syslog.1` | `numbered` | `syslog` | `1` | number |
| `jobs.log.11.gz` | `numbered` | `jobs.log` | `11` | number |
| `hwlog.0` | `numbered` | `hwlog` | `0` | number |
| `my app (1).log.2.gz` | `numbered` | `my app (1).log` | `2` | number |
| `report.2023` | `numbered` | `report` | `2023` | date (a year) |
| `gate.log-20261001.gz` | `dated` | `gate.log` | `20261001` | date |
| `syslog-20260401-1775001601.gz` | `dated` | `syslog` | `20260401-1775001601` | date |
| `app.log.2026-10-01_12` | `dated` | `app.log` | `2026-10-01_12` | date |
| `access_log.1774915200` | `dated` | `access_log` | `1774915200` | date |
| `app-2026-10-01.3.log.gz` | `dated-ext` | `app.log` | `2026-10-01.3` | date |
| `postgresql-2026-10-01_000000.log` | `dated-ext` | `postgresql.log` | `2026-10-01_000000` | date |
| `app.1.log.gz` | `numbered-ext` | `app.log` | `1` | number |
| `app-2.log` | `numbered-ext` | `app.log` | `2` | number |
| `system@b6423d6d2ca543b08b82cd46fafca6e4-0000000000000001-00065db7fbffd8e8.journal` | `journal` | `system.journal` | `00065db7fbffd8e8` | head time |
| `user-1000@b6423d6d2ca543b08b82cd46fafca6e4-0000000000000007-00065db7fc111b8d.journal` | `journal` | `user-1000.journal` | `00065db7fc111b8d` | head time |
| `syslog.123456` | none | | | |
| `system@00065db7fbffd8e8-6b3c1b6d0b0a5c9e.journal~` | none | | | |

A number of four digits from 1970 to 2100 where `N` goes
(`report.2023`, `app.2024.log`) is a year: such a file is a yearly part,
ordered by its year, and never the 2023rd rotation with 2,022 missing
parts before it.

### Grouping

1. Files are grouped by directory and chain name. Parts of one chain
   may match different templates (`syslog.1` and
   `syslog-20261001.gz`).
2. The file named exactly like the chain is its active part. When
   archives of a journal chain are in the directory
   (`user-1000@….journal`), the file named like that chain is its
   active part even when its name has another template's shape:
   `user-1000.journal` is then the active file of its archives, not a
   part of `user.journal`. Without such archives it is matched as any
   name is (`user-1000.journal`, like `app-1.journal`, is a
   `numbered-ext` part of `user.journal`).
3. A chain needs two parts; the active file counts when it exists. One
   file alone is no chain.
4. One generation in several encodings (`app.log-2031061408`, its `.gz`
   and its `.zst`) is one part. rx reads the encoding that comes first
   in this order, by the bytes of each file, not by its name: plain,
   seekable zstd, zstd, gzip, bzip2, xz. The others are the part's
   `duplicates`; a search skips them with the reason `duplicate_part`.
   So `task.log-2031061408` beside `task.log-2031061408.gz` is one part,
   and no chain.
5. Left out of every chain: directories, hidden entries (unless
   `--hidden`), names that end in `.tmp`, and files that are not text by
   the rule every command applies (a NUL byte in the first 8 KiB of the
   text), so `logins` and `logins.1` are no chain. An empty file is text: a
   chain of empty files is a chain, and it is ready with 0 lines. A
   journal chain keeps its files that are not text as parts, and is
   invalid for them (see [Rotated journals](#rotated-journals)).
6. A file whose name makes it a part but which cannot be opened (its
   permissions, an I/O error) stays a part, named in `unreadable`; the
   chain is invalid until it can be read.
7. A chain may have at most 10,000 parts. A larger one is listed with
   `too_many_parts`; `rx logs show` describes it as invalid with that
   reason (exit 6), and `rx logs samples` refuses it; a search searches
   its files one by one, as files of their own.

### Missing parts

In a chain with numbered parts, every number from the lowest expected
one to the highest present must exist. The lowest expected number is 0
when a `.0` part exists, else 1. Each absent number is a **missing
part**, named as it would be without a compression suffix (`jobs.log.3`,
since rx cannot know whether it was compressed). Missing parts are
named only when no more numbers are missing than numbered parts are
present (`x.1` beside `x.500` names none), at most 100 of them;
`missing_count` says how many are missing in all. Dated parts are never
missing: rotation skips quiet days by design. A missing part does not
make a chain invalid; it is shown where it would be.

## Order by time

A chain's **provisional order** comes from the names: by key, in the
template's direction (a higher number is older, a lower date is older),
then by modification time, the active part last. When one chain mixes
numbered and dated names, the kind whose newest file is older comes
first. The provisional order is only a guess: log4j numbers the other
way round, and a 10-digit key may be a date or an epoch.

The real order comes from the timestamps: the parts with lines are
sorted by their first timestamp, ties keeping the provisional order. An
empty part keeps its provisional place. Before the chain is ready, the
provisional order is used.

A chain of rotated systemd journals is ordered by its parts' headers
instead, from the start: see [Rotated journals](#rotated-journals).

## Checks, states and `idx`

A chain is valid when:

| Check | Reason when it fails |
|---|---|
| Every part with lines has timestamps rx recognizes (see [Timestamps](timestamps.md)); parts may write different formats | `no_timestamps` |
| Sorted by time, no part's highest timestamp is later than the next part's first timestamp by more than `RX_CHAIN_OVERLAP_SECONDS` (default 60): this covers a program that writes to `.1` for a short time after a rotation | `overlap`, with the overlap in `overlap_ms` |
| The active file, when it has lines, comes last | `active_not_last` |
| Every part can be opened and read | `unreadable` |
| It has at most 10,000 parts | `too_many_parts` |

Empty parts add no lines and take no part in the checks. All times are
compared as UTC instants, each part read the way one file is read (see
[Times of a chain](#times-of-a-chain)).

A journal chain is checked by its parts' headers (`entries_overlap` in
place of `overlap`): see [Rotated journals](#rotated-journals).

To check these and to number the lines, rx needs each frozen part's line
count, first timestamp and highest timestamp. A frozen part's
[line index](line-indexes.md) gives all three without reading the part.
The active part needs no index: nothing is numbered after it, and its
first timestamp comes from a read of its head (a gzip, bzip2, xz or
plain zstd active file, or an active journal, gives it only through its
index).

| State | When | What works |
|---|---|---|
| `pending` | A frozen part with lines has no current line index, or a gzip, bzip2, xz or plain zstd active file, or an active journal, has none | Each part can be read on its own; no global line numbers, no time queries |
| `ready` | Every frozen part is known and every check passed | Everything |
| `invalid` | A check failed; `reasons` say which, naming the parts | `rx logs show` prints it and exits 6; `rx logs samples` and `GET /v1/logs/samples` refuse it (exit 6, `422`); a search still searches its parts, as files of the chain without global numbers |

`rx logs show`, `rx logs time-range` and `rx logs samples` never leave
a chain pending: they read a frozen part without a stored index in full
and index it in memory, store nothing, and answer as a fully indexed
chain would. The HTTP routes never read a whole part inside a request:
a pending chain starts its [index task](#the-chains-index-task) and is
ready once the task ends. `rx logs trace` describes chains from stored
indexes only, like the routes (see [Searching](#searching)).

`idx` in a listing (`is_indexed` in `GET /v1/logs/chains`, the `IDX`
column of `rx logs list`) means that every frozen part has a current
line index of the file the listing found; an empty frozen part needs
none and counts as indexed. In a description each part's own
`is_indexed` says whether an index of it is stored, so an empty part
shows `false` there. The active part's index does not count: on a live
log it is almost never current.

## One numbering

`global_start` of a part is the global number of its first line: 1 plus
the lines of the parts before it. Line `L` of a part is global line
`global_start + L − 1`. A part's last line is its own line even when the
part does not end with a line break, so a part never joins its last line
to the next part's first.

Global numbers exist only when the chain is ready. Before that, every
global number is `-1` in JSON and `?` in human output, as everywhere in
rx: `-1` means "not computed", and a number rx fills in is never wrong.
A search match that its part's scan left unnumbered (a scan cut short
by `--max-results`) has `chain_line` `-1` too:
`rx samples PART --offsets=OFFSET` gives its line in the part, and
`global_start − 1` plus that line is its global line.

The active part may grow: its new lines take the numbers after its last
line and change no earlier number.

## Reading lines

[`rx logs samples`](../cli/logs.md#rx-logs-samples) and
[`GET /v1/logs/samples`](../api/endpoints/logs-samples.md) take a
position three ways:

| Given as | Example | When |
|---|---|---|
| A global line or range | `--lines=8001`, `--lines=100-200`, `--lines=-50` | Ready |
| A part and its local line | `--part=syslog.3.gz --lines=500` | Pending or ready |
| A time or time range | `--timestamps=2026-10-03T14:00..2026-10-03T15:00` | Ready |

Each position's lines come back as **pieces**, one per part its window
touches, each saying which part it is from, its first local and global
line, and the `rx samples PART --lines=A-B` command that gives exactly
those lines from the part. Context crosses part edges in a ready chain.
Over HTTP, `RX_SAMPLES_MAX_LINES` and `RX_SAMPLES_MAX_BYTES` bound the
whole answer, summed over every position and piece.

A chain is pending over HTTP only: `rx logs samples` indexes in memory
what it needs, and stores no index (a part without a current index is
read from its text). Before the chain is ready, a part is read alone: a
position addressed to a part is answered at once, its context stops at
the part's edges, and the timestamp read-back (below) stops at its
first line. A position by global line or by time waits for the chain's
index task.

### Times of a chain

Each part's timestamps are read the way
[`rx time-range`](../cli/time-range.md) reads one file: a part whose
timestamps carry no zone is read in `RX_LOG_TZ` (or `--file-tz=`), one
whose timestamps carry zones as instants, and a year-less timestamp
(`Oct  7 00:15:01`) takes its year from its own part's modification
time. Parts may write different formats and zones.

The line at a time `T` is the first line, in the chain's order, whose
own timestamp is at or after `T`, which is the answer a scan of the
whole chain gives:

- The part that holds it is the first whose highest timestamp reaches
  `T` (a part whose lines go back in time is still found), and the
  per-file search finds the line in it.
- `T` in a time gap between two parts gives the first line of the later
  part; `T` before the chain gives line 1; `T` after it gives no line
  (`-1`).
- The query is read once for the whole chain, as one file holding the
  chain would read it from its head: in the format of its first part
  with timestamps.
- A time of day without a date (`--timestamps=14:00`) takes its date
  from the chain's first and last timestamps, which must fall on one
  day, as one file's must; on a chain that spans several days it is
  refused (exit 2, `400`).
- Under `--file-tz=`, a part whose lines write several zone offsets (a
  change of daylight saving time inside it) has only an upper bound of
  its highest time (`max_is_bound`): it is searched, and when it holds
  no line at or after `T` the search moves on to the next part.

A line without a timestamp of its own (a traceback, a continued
message) carries the timestamp of the nearest earlier line that has
one, within `RX_TIMESTAMP_LOOKBACK_KB`. In a ready chain that look back
continues into the parts before, so the lines at the start of a part
that continue a record the part before began get the timestamp the
concatenation gives them. It is answered from the earlier part's index.
Two rare cases answer `null` where the concatenation has a value, and
never a wrong value: under `file_tz` an earlier part whose zone offset
changes more often than its index records, and over HTTP a line at
exactly the look back's distance when deciding it would decode more of
the earlier part than is left of `RX_SAMPLES_MAX_BYTES`.

## Searching

[`rx logs trace`](../cli/logs.md#rx-logs-trace) and
[`GET /v1/logs/trace`](../api/endpoints/logs-trace.md) search as
`rx trace` does, with each path read as a directory (its files grouped
into chains), a chain's handle, or a file (a part's own path is a
file). Each chain's parts are searched in the chain's order, each as one
file by the trace engine with its own line numbers, byte offsets,
context window, trace cache entry and line index. A match in a part
also gets `chain_line`, its global line. Context never crosses a part's
edge. Another encoding of a part is skipped as `duplicate_part`, and
what the paths reach more than once is searched once.

With `--time` (`time=true` over HTTP) each match also gets `time_ms`,
the time of its line. In a ready chain it is the time the concatenation
gives the line, by the rule above: a line at the top of a part may take
the timestamp of the part before it
([The time of each match](../cli/logs.md#the-time-of-each-match)).

A search never reads a part to describe its chain: each chain is
described from its parts' stored line indexes and the head and tail of
its active file, and no index build starts. A capped search
(`--max-results=`) therefore reads what `rx trace` reads on the same
files, however large the parts. A chain with a frozen part not indexed
yet is `pending`: its parts are searched in the provisional order and
its matches have `chain_line` `-1`; when it has a match,
`rx logs trace` names `rx logs index` on stderr for it. An invalid
chain is still searched, its matches without a chain line.

## The chain's index task

Under `rx serve` a chain's parts are indexed by one background task
per chain (operation `chain_index`, followed at
[`GET /v1/tasks/{id}`](../api/endpoints/tasks.md)):

- `GET /v1/logs/chain` and `GET /v1/logs/samples` start it for a pending
  chain, for the parts the chain waits for: the frozen parts with lines
  and no current index, and a gzip, bzip2, xz or plain zstd active file
  without one.
  `POST /v1/logs/index` and `rx logs index` build every part, the active
  file too, whose index speeds a jump inside it until it grows.
- Every part is indexed whatever its size: `RX_LARGE_FILE_MB` does not
  apply.
- One task per chain: it is known by its directory's device and inode
  and its name, so two paths to one directory share it. A second start
  joins the running task.
- Each part build is a task of its own (operation `index`), the same
  build a samples lookup in that part starts. The part builds share
  `RX_MAX_INDEX_BUILDS` with every other background build: the chain
  task submits at most that many parts at a time and the next as one
  ends, and the part builds of all chains together take at most half of
  the queue of 256 builds, so a lookup in another file always finds
  room, however many chains are pending.
- At most 128 chains' index tasks run or wait at once, as many as that
  half of the queue has places. Past that a pending chain gets no task:
  its description and the answer to a samples request addressed to a
  part name none (`index_build` null) and say why
  (`index_build_refused`), and `POST /v1/logs/index` and a samples
  request that needs the chain ready answer `503` with
  `Retry-After: 5`, until one of those tasks has ended. A chain waiting
  for room waits in line, and each build's end lets one go on.
- Finished part builds are kept apart from other tasks, at most 256 of
  them, the oldest dropped first. A chain of thousands of parts cycles
  through that share and never drops a task another client follows; a
  part build it started may be gone from `GET /v1/tasks/{id}` once 256
  later part builds have ended.
- The first part whose build fails fails the task. How the task ended
  is kept with the chain for `RX_TASK_TTL_MINUTES`, so a description
  names the failure, and describing the chain again does not restart
  it; `POST /v1/logs/index` does.

## Live logs

rx keeps no state about a chain. It finds the chain again from the disk
on every request, and memory caches only make answers faster: a
description of a chain whose frozen parts are all indexed is kept for
the next request (at most 64 chains and 40,000 parts), and a change to
any frozen part's stat or index file makes it unused.

- **Growth.** The active file may grow by appending. Its new lines
  take the numbers after it; no earlier number changes, and the
  fingerprint stays the same.
- **Rotation.** A rename, a compression, a deletion, a new part or a
  write to a frozen part changes the **fingerprint**: the first 16 hex
  digits of a SHA-256 over the parts in the provisional order, each
  frozen part by its name, device, inode, size and modification time,
  the active part by its name, device and inode only. A client keeps the
  fingerprint of the description it read and sends it back
  (`--fingerprint=`, `fingerprint=`). When the files changed since, the
  answer is `409` with the current description, or exit 7. A part
  renamed or replaced between the listing and its read is refused the
  same way. The client finds its place again by time: a rotation never
  changes a line's timestamp.
- **Re-indexing.** A line index is found by its file's path. A numbered
  rotation renames every part (`.1` becomes `.2`, …), so every frozen
  part is indexed again and the chain is pending meanwhile; a dated
  rotation adds one part to index. An index of a path that no longer
  exists stays in the cache.
- **Truncation.** A truncation of the active file in place, with no new
  part, does not change the fingerprint; the active file is then read
  as a truncated single file is. With `copytruncate` a new `.1`
  appears, so the fingerprint changes.

## Rotated journals

systemd-journald writes its log into binary journal files, which rx
reads as text. It writes the active journal `system.journal` (and one
per user, `user-1000.journal`) and, when it rotates, renames it to an
archive, `system@{id}-{seqnum}-{time}.journal`, and starts a new one.
These files form a **journal chain**: a chain with a part the `journal`
template names. Archives copied from a server without their active
journal form a chain too, and beside its archives `user-1000.journal`
is the active file of its own chain, not a part of `user.journal`. A
journal chain differs from other chains in which files it keeps, its
order and its checks; its text, its numbering, its times, its samples
and its search follow the rules of every chain.

**Order.** The text of a journal shows each entry's time as the program
that logged it gave it, and that time may go back (a clock set back, a
program that sends its own time). So a journal chain is not ordered by
the timestamps of its text, but by its parts' headers (the first 208
bytes of each file), as systemd orders journal files:

1. journald numbers the entries of all its journals with one counter,
   whose id each header holds (`seqnum_id`). The parts of one counter
   are ordered by the sequence number of their first entry.
2. The parts of each counter stay together, and the counters are
   ordered by the time of the first entry of their first part. A new
   counter starts when journald starts without its earlier state.
3. A journal without entries, an empty file and a part that is not a
   journal keep their provisional place.

The order needs no line index: a pending journal chain lists its parts
in this order already. The line counts still come from the parts' line
indexes, as for gzip parts, so a journal chain is pending until each
frozen part has one, and until the active journal has one too (its
first timestamp comes only from its index, as a gzip active file's
does).

For the parts of one counter, the chain's text is what `journalctl`
prints over all of them (`journalctl --file=P1 --file=P2 …`, with the
options rx renders one journal with). For the parts of two counters it
is not: `journalctl` interleaves their entries by time, while rx gives
the entries of each counter in one block, in the order above.

**Checks.** A journal chain is valid when:

| Check | Reason when it fails |
|---|---|
| Two neighboring parts of one counter hold no entry in common: the earlier part's last sequence number is below the later part's first. A copy of a part left beside it fails this | `entries_overlap`, naming both parts |
| The active journal, when it has entries, comes last | `active_not_last` |
| Every part can be read as a journal | `unreadable`; for a part whose bytes are not a journal (a text or binary file named `system.journal`, or named like an archive), or whose header rx cannot read (an incompatible flag rx does not know), the message reads `NAME cannot be read as a journal: …` |
| It has at most 10,000 parts | `too_many_parts` |

The time overlap check (`overlap`) does not apply: times that go back
are normal in a journal. `no_timestamps` does not happen: every line of
a journal's text starts with its time. No part is missing: the numbers
between two archives belong to journald's other journals, and journald
deletes old archives itself.

The time gaps of a journal chain come from the parts' shown times, which
may go back, so a time that goes back may hide a gap.

A journal journald disposed of because it found it damaged
(`system@{time}-{random}.journal~`) matches no template and stays a
single file. A damaged journal rx can read stays in its chain: its text
leaves the damaged entries out, and its line index counts them.

A member of a journal chain that is not text stays in the chain too,
where a chain of text logs leaves such a file out: a binary file named
`system.journal`, or an archive whose header rx cannot read (an
incompatible flag of a newer systemd). Leaving it out would leave a
chain that looks whole while its entries are lost; it makes the chain
invalid instead, with `unreadable`.

## Limits

| Limit | Value |
|---|---|
| Parts of one chain | 10,000; more is `too_many_parts` |
| Missing parts named | 100; `missing_count` counts them all |
| Overlap between neighboring parts | `RX_CHAIN_OVERLAP_SECONDS`, 60 by default, 0 to 86400 |
| Time gaps | Reported in a ready chain of four parts with lines or more, where the time from a part's highest timestamp to the next part's first is more than 1.5 times the median distance between neighboring first timestamps; a gap does not make a chain invalid; in a journal chain the times are the parts' shown times, so a time that goes back may hide a gap |
| Kept descriptions | 64 chains and 40,000 parts in all |
| Time values in one samples request | 1,000 |
| Lines and bytes of one samples answer | `RX_SAMPLES_MAX_LINES`, `RX_SAMPLES_MAX_BYTES` (HTTP), over the whole answer |

Every part goes through the same checks as a file named on its own: the
search roots, the hidden-entry rule and the pin that refuses a file
replaced between its check and its read. `--part=` and `part=` take a
bare name that must be one of the chain's parts.

## Not supported

- Byte offsets in a chain (`--offsets=`): a search gives each part's
  own offsets, and `rx samples PART --offsets=` reads them.
- Parts in another directory (logrotate's `olddir`), and the
  daemontools and s6 log directories.
- Names with two-digit years or `MM-dd-yyyy` dates.
- Templates of one's own: the table is fixed.
- Finding a part's index by device and inode: a numbered rotation
  indexes every frozen part again.
- Removing the indexes of parts that no longer exist.
- Context that crosses a part's edge in a search.
- Signature findings of a chain, and `rx compress` of a chain.
- `--fingerprint=` on `rx logs trace`: one search can find several
  chains, and each one's entry in `chains` carries its fingerprint.
- `chain_line` in webhook payloads: a chain search fires the webhooks
  of a trace, with each part's own line.
- An active file that starts with a block of NUL bytes (a writer that
  does not append) is not text, so it drops out of its chain.
- rx-python (the `rx-tool` package) has no log chains.

## See also

- [`rx logs`](../cli/logs.md) — the commands
- [`GET /v1/logs/chains`](../api/endpoints/logs-chains.md),
  [`GET /v1/logs/chain`](../api/endpoints/logs-chain.md),
  [`POST /v1/logs/index`](../api/endpoints/logs-index.md),
  [`GET /v1/logs/samples`](../api/endpoints/logs-samples.md),
  [`GET /v1/logs/trace`](../api/endpoints/logs-trace.md) — the routes
- [Line indexes](line-indexes.md) — what a part's index holds
- [Timestamps](timestamps.md) — the formats rx recognizes
- [Configuration](../configuration.md#log-chains) — `RX_CHAIN_OVERLAP_SECONDS`
