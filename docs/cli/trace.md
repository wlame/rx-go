# `rx trace`

Search one or more files or directories for regex patterns using
parallel chunking.

## Synopsis

```text
rx trace [PATTERN] [PATH ...] [flags]
rx trace -e <PATTERN> [-e <PATTERN> ...] [PATH ...] [flags]
rx trace --signatures[=LIST] [-e <PATTERN> ...] [PATH ...] [flags]
rx [PATTERN] [PATH ...] [flags]     # trace is the default subcommand
```

## Description

`rx trace` is the primary search command. It accepts one or more regex
patterns and one or more paths, then:

1. Splits each large file into byte-aligned chunks (see
   [concepts/chunking](../concepts/chunking.md))
2. Launches a goroutine pool to scan chunks in parallel via `ripgrep`
3. Consults the on-disk trace cache — a valid cache entry bypasses
   re-scanning entirely
4. Numbers the matches a `--max-results` cap left unnumbered, from the
   file's line index when one exists (see below)
5. Optionally fires webhooks per file / per match / per run completion
6. Emits matches sorted by file, in the order the paths were given or
   walked (`f1`, `f2`, …, `f10`), then by byte offset, then by pattern
   in the order the patterns were given (`p1`, `p2`, …, `p10`). A
   `--max-results` cap keeps the first of the matches found in this
   order

The underlying regex engine is `ripgrep`, so the supported regex syntax
is Rust's `regex` crate with `ripgrep`'s flag extensions.

## Flags

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `-e`, `--regexp`, `--regex` | `string[]` | — | Regex pattern (repeatable). An empty pattern is refused (exit 2, `pattern must not be empty`); `^` matches every line |
| `--path`, `--file` | `string[]` | — | Path to search (repeatable; alias of positional) |
| `--max-results` | `int` | `0` | Maximum matches to return; `0` = unlimited. A negative value is refused (exit 2) |
| `--samples` | `bool` | `false` | Show context lines using the default window (3) |
| `--context` | `int` | `0` | Context lines before and after each match; `0` or more |
| `-B`, `--before` | `int` | `0` | Lines before each match (overrides `--context`); `0` or more |
| `-A`, `--after` | `int` | `0` | Lines after each match (overrides `--context`); `0` or more |
| `--json` | `bool` | `false` | Emit machine-readable JSON |
| `--color` | `string` | `auto` | Colorize output: `always`, `never`, or `auto` |
| `--no-color` | `bool` | `false` | Alias for `--color=never`; wins over `--color` |
| `--request-id` | `string` | auto (UUID v7) | Custom request ID for log correlation |
| `--hook-on-file` | `string` | `RX_HOOK_ON_FILE_URL` | Webhook URL, fired per file |
| `--hook-on-match` | `string` | `RX_HOOK_ON_MATCH_URL` | Webhook URL, fired per match (requires `--max-results`) |
| `--hook-on-complete` | `string` | `RX_HOOK_ON_COMPLETE_URL` | Webhook URL, fired once per invocation |
| `--no-cache` | `bool` | `false` | Don't consult or write the trace cache |
| `--no-index` | `bool` | `false` | Neither read nor write a line index; number lines by counting instead (same answer) |
| `-r`, `--recursive` | `bool` | `true` | Recurse into subdirectories (default; present for compatibility) |
| `--no-recursive` | `bool` | `false` | Stop at top-level directory entries |
| `-i`, `--ignore-case` | `bool` | `false` | Match case-insensitively (ripgrep `-i`) |
| `-w`, `--word-regexp` | `bool` | `false` | Match only whole words (ripgrep `-w`) |
| `-x`, `--line-regexp` | `bool` | `false` | Match only whole lines (ripgrep `-x`) |
| `-F`, `--fixed-strings` | `bool` | `false` | Treat every pattern as literal text (ripgrep `-F`) |
| `-P`, `--pcre2` | `bool` | `false` | Use the PCRE2 engine, for look-around and backreferences (ripgrep `-P`) |
| `--signatures` | `string` | — | Scan the files for [signatures](../concepts/signatures.md) too: a selection such as `--signatures=traceback,sql`; a bare `--signatures` is the default set. Every positional is then a path. See [Signatures](#signatures) |
| `--mask-secrets` | `bool` | `RX_MASK_SECRETS`, else `false` | With `--signatures`: mask what the signatures with `redact: true` match in the text of every finding and in the findings cache ([Masking](../concepts/signatures.md#masking)). Off by default; `--mask-secrets=false` turns it off when `RX_MASK_SECRETS` is on |
| `--rule` | `string[]` | — | Evaluate a [rule](../concepts/rules.md) on every file and answer yes or no for each: a rule id, or a condition in single quotes (`--rule='error-line AND NOT retry-ok'`); repeatable. Every positional is then a path. Exit 8 when no file matched. See [Rules](#rules) |
| `--time` | `bool` | `RX_TIME`, else `false` | Read the log's timestamps for the answer. Every match gets the time of its line (`time_ms`, and the time at the end of its line in the human list; [The time of each match](#the-time-of-each-match)). With `--signatures`: every finding gets its time (`time_ms`, and the time on its place line in the human output), and the default set includes the signatures that need every line's time ([Times](#times)). Without it no timestamp is read, and a match has no `time_ms` member. `--time=false` turns it off when `RX_TIME` is on. The human output prints the clock the log line writes, while `time_ms` is the instant read in `RX_LOG_TZ` ([The instant and the clock](../concepts/signatures.md#times-on-request)). `rx logs trace` takes it too, for the matches of a chain ([The time of each match](logs.md#the-time-of-each-match)) |

The spellings of one list flag may be mixed, and every value is kept in
the order given: `-e A --regex B` searches `A` and `B`
(`patterns {"p1":"A","p2":"B"}`), and `--file a.log --path b.log` both
files.

A count below `0` in `--context`, `--before`, `--after` or
`--max-results` has no meaning and exits 2 (`--context must be 0 or
more, got -1`); `0` keeps its meaning, no context or no cap.

`--debug` is still accepted so that old scripts keep working, but it
does nothing, is not listed in `--help`, and prints a deprecation note on
stderr.

### Colour

`auto` colours only when stdout is a terminal, and `NO_COLOR` or
`RX_NO_COLOR` in the environment turns it off. `--color=always` wins over
both, so a redirect still gets the sequences. An unrecognised value is a
usage error (exit 2).

The header labels are grey, the path bold cyan, the pattern bold magenta,
the time yellow and the match count bold green; a match line colours its
file, line, offset and pattern separately. rx-python emits the same
sequences in the same places.

Context lines are deliberately plain in both backends: they are file
content, and colouring them would compete with the match highlighting
rather than help it.

### Pattern and path resolution

- With **no `-e` flag**, no `--signatures` and no `--rule`: the first positional
  argument is the pattern. All remaining positionals are paths.
- With **one or more `-e` flags**: every positional argument is a path.
- With **`--signatures`** or **`--rule`**: every positional argument is
  a path, and a pattern, if any, goes with `-e`. A search with signatures may have no
  pattern at all, so a word in the first place is read as a path:
  `rx --signatures=traceback ERROR app.log` looks for a file named
  `ERROR` (exit 3 when there is none). Write the pattern with `-e`:

  ```bash
  rx --signatures=traceback -e ERROR app.log
  ```
- With **no paths** and stdin is not a pipe: defaults to `.` (current
  directory).
- With **`-` as a path**, or with no paths and a pipe on stdin: the
  piped input is spooled to a temporary file and searched, and the
  output names that file. The file is removed when the search ends,
  and no trace-cache entry is written for it. Ctrl-C or SIGTERM while
  the input is still being read stops `rx` at once: the file is
  removed, nothing is printed, and the exit code is 5.
  A `-` whose input is empty searches nothing and reports no matches,
  rather than falling back to the current directory.
  With no paths, when nothing has arrived on stdin after one second,
  `rx` prints once on stderr `Hint: no PATH given, so rx is reading the
  text to search from standard input; pass a PATH to search files, or
  '-' to read standard input on purpose` and keeps reading: a forgotten
  path under a job runner whose stdin stays open would otherwise look
  like a hang. `-` never gets the hint.
- A file reached twice is searched once, under one id, so each of its
  matches comes once: the same path given twice, a directory and a
  file in it, a directory and its subdirectory, a path and a symbolic
  link to it, or two spellings of one path (`./a.log` and its absolute
  path). The file keeps the first spelling it was reached under. Two
  hard links are two files, and so are two spellings of a directory
  that differ only in case on a case-insensitive disk: where `rx`
  cannot tell that two paths are one file, it searches both.
- ripgrep's matching flags `-i`, `-w`, `-x`, `-F` and `-P` are `rx`
  flags, accepted anywhere on the line, and reach ripgrep on every path:
  plain files, compressed streams, seekable frames and the trace cache.
  Any other flag is a usage error (exit 2). The set is closed on purpose:
  ripgrep also has flags that run a program (`--pre`), change the output
  `rx` parses (`--count`, `--files`) or let a match span lines
  (`--multiline`), which chunked scanning cannot honour.

### Context flags precedence

`--before` and `--after` override `--context`, and any of the three is
enough on its own — `--samples` is only a shorthand for the default window
of 3 lines. An explicit zero wins over that shorthand, so
`--samples --context=0` prints the matched lines and nothing around them.

Context is printed under a `Context (N before, N after):` heading, grouped
by file, the files in the order of the match list. Overlapping windows
are merged so no line is printed twice, a gap between regions is drawn
as `--`, and each line carries its number with `:` for a match and `-`
for context:

```text
Context (1 before, 1 after):

/var/log/app.log
2- line two beta
3: line three ERROR here
4- line four delta
```

rx-python prints exactly the same text for one file; it lists several
files by path, and ten or more files or patterns as text (`f10` before
`f2`).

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

## Signatures

`--signatures` scans every text file the search covers for
[signatures](../concepts/signatures.md) as well: tracebacks, secrets,
SQL, runs of empty lines and the rest. The answer adds the findings to
the matches.

```bash
rx --signatures app.log                              # the default set, no pattern
rx trace --signatures=traceback,sql app.log /var/log/
rx --signatures=all,-pii -e timeout app.log          # matches and findings
rx --signatures --mask-secrets app.log               # secrets masked in the findings
rx --signatures --time app.log                       # every finding with its time
```

- The value is a [selection](../concepts/signatures.md#selection): ids,
  groups, tags, `all`, `default`, and `-word` to remove one. It needs
  `=`; a bare `--signatures` is `default`. An unknown word exits 2 with
  up to five close names, before any file is read.
- With the flag, every positional is a path (see above); patterns go
  with `-e`. Without a pattern the search runs no ripgrep and has no
  match.
- Every text file is scanned, each with its own entry in the
  [findings cache](../concepts/caching.md#findings): a second
  run reads the findings from there and scans only the signatures it
  lacks. A file that is not text, or cannot be read, is listed under
  `Files skipped` with the reason, as for the search.
- `--no-cache` skips the findings cache too: nothing is read from it or
  written to it. Piped stdin is never cached.
- `--max-results` caps the matches only; every finding is kept, up to
  `RX_FINDINGS_MAX_PER_SIGNATURE` per signature and file.
- `-B`, `-A` and `--context` (and the window of `--samples`) add the
  same lines before the first line and after the last line of each
  finding.
- Secrets are shown as the file holds them unless masking is on:
  `--mask-secrets`, or `RX_MASK_SECRETS=1` without the flag
  ([Masking](../concepts/signatures.md#masking)). A masked run and a
  shown run never share a cache entry: switching scans the file again.
- Times are read only on request; see [Times](#times).
- Log chains are not scanned: `rx logs trace` has no `--signatures`.

### Times

A run reads the log's timestamps for its findings only when it asks for
times: `--time`, or `RX_TIME=1` without the flag (`--time=false` turns
them off either way). The whole rule is on the signatures page,
[Times on request](../concepts/signatures.md#times-on-request).

- **With times**, every finding has its time (`time_ms`), and the human
  output prints it on the finding's place line. The default set is
  whole.
- **Without times**, no timestamp is read for the findings: every
  `time_ms` is `null` and the place line has no time. The default set (a bare `--signatures`,
  `default`, `-default`) leaves out the signatures that need every
  line's time: the built-ins `log-burst`, `time-gap`, `time-backwards`
  and `unprefixed-run`, and a signature of your own on the `density`,
  `time-gap`, `time-backwards` or `unprefixed` measure. `rx signatures`
  marks them `needs --time`. A selection that names one (its id, its
  group such as `time`, a tag, `all`) still runs it, and every finding's
  `time_ms` stays `null`, that signature's and the others'.
- A file scanned without times is `partial` in `finding_summary`: the
  default set is measured whole. A later run with `--time` scans only
  the signatures the file lacks, and gives the cached findings their
  times by reading around each of them, without scanning again.

```bash
rx --signatures app.log                    # default set without the four, no times
rx --signatures --time app.log             # the whole default set, every finding timed
RX_TIME=1 rx --signatures app.log          # the same as --time
rx --signatures=time app.log               # the time group runs; time_ms is null
```

### Human output

After the matches part comes a count line and every finding, by file
and then by line:

```text
Findings: 3 in 1 file (python-traceback 1, error-line 2)

app.log:2  error-line  severity · medium
  2: ERROR boom one

app.log:4-6  python-traceback  traceback · high
  4: Traceback (most recent call last):
  5:   File "a.py", line 1
  6: ValueError: bad
```

- The count line gives every finding of every file, the files that hold
  one, and each signature's count in catalogue order; when the cap kept
  fewer findings of a signature than it found, it says how many are
  listed.
- Each finding is `path:start[-end]  id  group · level`, then its lines,
  numbered, `:` after a finding's own line and `-` after a line asked
  for around it.
- With `--time` (or `RX_TIME=1`), a finding that has a time gets it at
  the end of its place line, as the log line writes its wall clock,
  with milliseconds only when they are not zero:
  `app.log:4-6  python-traceback  traceback · high  2026-03-02 09:00:07`,
  `… 2026-03-02 09:00:07.250`. A line stamped `2026-01-15T10:00:05+01:00`
  prints `2026-01-15 10:00:05`, whatever `RX_LOG_TZ` is. A finding
  without a time, and every finding of a run without times, prints the
  place line alone. The time is never colored.
- A line of a finding, or a line asked for around it, longer than
  `RX_MAX_LINE_TEXT_BYTES` (1 MiB by default) shows its first bytes and
  ends with ` [line truncated]`, as a cut match line does. The JSON
  answer gives the same cut text without a mark.
- A finding longer than 20 lines prints 20 and the command for the rest:
  `… 380 more lines: rx samples app.log --lines=24-403`. A path that
  holds a control byte, or a byte that is not UTF-8, is written there as
  a `$'…'` word with escapes
  (`rx samples $'a\x1b[31m.log' --lines=24-403`), which bash and zsh read
  back as the file's name; in the place line it is escaped
  (`a\x1b[31m.log:4-403`).
- `--color` colours the place, and the id and level by level (info
  grey, low blue, medium yellow, high red, critical bright red).

### JSON

`--json` keeps every member of the answer and adds three:

| Member | Shape |
|---|---|
| `signatures` | `{id: {name, group, level, kind}}` for every signature of the selection |
| `findings` | `[Finding]`, ordered by file id, first line, last line, then signature id |
| `finding_summary` | `{file_id: {state, signatures: {id: {count, stored}}}}` |

A finding:

| Field | Type | Notes |
|---|---|---|
| `signature` | string | the id |
| `file` | string | the file's id in `files` (`f1`) |
| `start_line`, `end_line` | int | 1-based, inclusive |
| `start_offset`, `end_offset` | int | byte offsets in the text (decompressed for a compressed file), end exclusive |
| `time_ms` | int or null | with times (`--time` or `RX_TIME`): the time of the first line, or of the nearest earlier stamped line within `RX_TIMESTAMP_LOOKBACK_KB`, in milliseconds since the Unix epoch; a file whose timestamps carry no zone is read in `RX_LOG_TZ`, as `rx samples` reads it. `null` when there is none, and always `null` in a run without times ([Times](#times)) |
| `excerpt` | string | the first line, masked when masking is on, cut to 200 bytes |
| `value_start`, `value_end` | int, optional | the value's bytes in the first line |
| `masked` | bool, optional | true when anything in the excerpt, the lines, or the `before` and `after` lines was masked, or the signature redacts and masking is on; never set with masking off |
| `lines` | [string] | the finding's lines, each without its line ending |
| `before`, `after` | [string], optional | the lines `-B`, `-A` or `--context` asked for |
| `lines_truncated` | bool, optional | the text budget ran out at or before this finding |

`count` is every finding of the signature in the file, those past the
cap included, and `stored` how many the answer lists. `state` is `full`
when every signature of the default set has an answer for the file
(cached or just scanned), `partial` otherwise. `cli_command` holds the
whole command, the selection spelled out (`--signatures=default` for a
bare flag), `--mask-secrets` when the run masked, from the flag or
from `RX_MASK_SECRETS`, and `--time` last when the run read times, from
the flag or from `RX_TIME`; without `--signatures` it stays `null` and the answer has
exactly the members it had before (and `time_ms` on each match of a run
with times: [The time of each match](#the-time-of-each-match)).

### The text of a finding

`lines`, `before` and `after` are read from the file when the answer is
made, in one pass per file that seeks to each finding where the file
allows it (a plain file, or a seekable zstd file with its frame table);
a compressed stream is read from its start up to its last finding.

- Each line holds at most `RX_MAX_LINE_TEXT_BYTES` bytes, cut on a
  character boundary, and is valid UTF-8 (a byte that is not becomes
  U+FFFD), as the excerpt is.
- The text of all findings together is limited by
  `RX_FINDINGS_TEXT_MAX_BYTES` (64 MiB), each line counted with one
  byte more for its line break. The finding at which it runs
  out and every finding after it keep their place and lose their text,
  with `lines_truncated: true`; the human output says so and gives the
  `rx samples` command.
- With masking off (the default) every line is the file's line as it
  is. With `--mask-secrets` (or `RX_MASK_SECRETS=1`) every line is
  masked as [Masking](../concepts/signatures.md#masking)
  says: every value a loaded redacting signature matches, selected or
  not, is masked, and every body line of a redacting `block` or `run`
  (every line a block joined after its anchor, every line of a run
  after its first) is `[masked, N bytes]` (N its length) in `lines`,
  `before` and `after` of every finding, so the base64 lines of a
  private key never show around an error line next to it. A line is
  masked before it is cut. The file itself stays readable through
  `rx samples`.
- The text never reaches past the end of the text the scan read: a log
  that grew since its scan shows its new lines after the next scan, so
  the rest of a key block written after the scan stays hidden.
- The matches of `-e PATTERN` (`matches[].line_text`,
  `context_lines`) are not masked: they are your own regex's output,
  not text of a finding, and a pattern that matches a secret prints it.

## Rules

`--rule` evaluates a [rule](../concepts/rules.md) on every text file
the paths cover and answers yes or no for each file; on yes it names
the finding that made each term of the condition true. The condition
language (operands, `AND`/`OR`/`NOT`, `SEQUENCE`, `WITHIN`, `COUNT`,
`K OF`, distances, the markers `START` and `END` of the start and the
end of the file, which match is reported) is described on the page
[Rules](../concepts/rules.md); rules declared in signature files are
described in [Signatures: rules](../concepts/signatures.md#rules). Two
points there often surprise: in a `SEQUENCE`, two findings on one line
stand in the order `rx signatures` lists, and a time that steps back is
levelled only over the findings of the same function's terms
([Things that may surprise](../concepts/rules.md#things-that-may-surprise)).

```bash
rx --rule=oom-then-disk /var/log/app/                       # a rule of your signature files
rx --rule='job-failed AND NOT job-retried' app.log          # a condition on the command line
rx --rule='[out-of-memory, ..1h, disk-full]' --rule='{error-line, connection-failure, 1m}' /var/log/app/
```

- The value is a rule id (a rule declared under `rules:` in one of your
  signature files) or else a condition. An id whose rule was refused
  when the file loaded repeats the load errors. Both are checked before
  any file is read: a condition that does not compile exits 2 with the
  reason, the condition and a caret under the place.
- **Quote the condition** in single quotes. A shell reads `!`, `&`, `|`,
  `(`, `[` and `{` itself: unquoted, bash and zsh expand
  `--rule={a,b,1h}` into `--rule=a --rule=b --rule=1h`, and rx answers
  `1h is a distance: was the condition quoted?`.
- `--rule` needs `=`; repeat the flag for more rules. A rule given twice
  is evaluated once.
- With `--rule`, every positional is a path and a pattern goes with
  `-e`, as with `--signatures`.
- The scan covers exactly the signatures the rules name, plus the
  selection of `--signatures` when that flag is given too, through the
  [findings cache](../concepts/caching.md#findings): a second run, even of
  a changed rule over the same signatures, reads the findings from there.
  Nothing about a rule is cached. `--no-cache`, `--mask-secrets`,
  `--max-results` (which caps the matches only) and piped stdin (`-`,
  never cached) behave as with `--signatures`.
- A condition that compares times turns the reading of times on by
  itself, as `--time` does: for the matches of `-e`, for the findings of
  `--signatures` and in `cli_command`. On a file whose head has no
  timestamp rx recognizes, such a rule is an error for that file
  (`error: the file has no timestamps, and the rule compares times`);
  the other files are still evaluated.
- The findings themselves are printed only with `--signatures`.

### What a rule prints

After the matches and the findings, one block per rule:

```text
Rule oom-then-disk: 1 of 3 files (1 no, 1 error)

srv/app.log  yes
  1  out-of-memory  line 2  offset 43   2026-03-02 09:00:05
  2  disk-full      line 4  offset 154  2026-03-02 09:41:10
srv/notes.txt  error: the file has no timestamps, and the rule compares times
```

The count line counts the files that matched, of every file evaluated.
A matching file lists its bound terms: the term's position in the
condition (from 1), the signature found, its lines, the byte offset of
its first line and, when the run read times, the time its log line
writes. A failed file says why. A file that answers `no` is only
counted, as `grep -l` lists only matching files, unless its answer may
change: `(may change: a signature reached the cap of kept findings)`
after the answer when a signature the condition needs reached
`RX_FINDINGS_MAX_PER_SIGNATURE`. A note `(N findings without a time took
no part)` says that some findings had no stamped line within the
lookback. A condition given inline is shown in its canonical form, in
single quotes.

### Rules in `--json`

With `--rule`, `--json` adds two members (without it the answer has
exactly the members it had before):

| Member | Shape |
|---|---|
| `rules` | `{key: {id, condition, signatures, needs_times, level, name}}`, keyed by the rule's id, or by the canonical condition of a rule given inline (whose `id`, `level` and `name` are `null`) |
| `rule_results` | `[{rule, file, matched, complete, untimed_findings, matches, error}]`, by rule in command-line order, then by file in the order of `files` |

`matches` is empty when the file did not match and holds one element
when it did: `{terms: [{term, operand, signature, start_line, end_line,
start_offset, end_offset, time_ms}]}`, one term per term of the
condition that made it true (`term` counts from 1 in written order, as
the human block does). `complete` is false
when the answer may change with the findings past the cap. `error` is
`null`, or `{code, message}` with the code `no_timestamps` (the rule
compares times and the file has none), `no_first_time` or
`no_last_time` (a time distance reaches `START` or `END` and the file
cannot give its first or last time; a stream-compressed file has no
last time without an index:
[Time to a marker](../concepts/rules.md#time-to-a-marker)) or
`not_scanned` (the file's scan failed; `skip_reasons` says why). A
marker binds no finding and has no entry in `terms`. `cli_command`
writes each rule as `--rule=ID`, or `--rule='CONDITION'` in canonical
form, and `--time` when the run read times, so the command gives the
same answer.

```console
$ rx --rule='job-failed AND NOT job-retried' srv/ --json | jq -r '.files[(.rule_results[] | select(.matched) | .file)]'
srv/app.log
```

### Exit codes of a run with `--rule`

| Code | When |
|---|---|
| 0 | at least one rule matched at least one file |
| 8 | every file was evaluated for every rule, and none matched |
| 1 | a file could not be evaluated (a time rule on a file without timestamps, a file whose scan failed); the other files were evaluated and every failure is reported, also when another file matched |

The codes a trace gives before any file is read keep their meaning and
win: 2 for a rule or a flag that is refused, 3 for a path that does not
exist (also among others: nothing is evaluated), 4 for a path outside
the search roots, 5 for an interrupt.

## Examples

### Simple literal search

```bash
rx "timeout" /var/log/app-2026-03.log
```

Prints the position of every match of the literal string `timeout`.
A large file is chunked and scanned in parallel; see
[performance](../performance.md) for measured times.

### Regex with multiple patterns

```bash
rx -e "error" -e "panic" -e "timeout.*ms" /var/log/app-2026-03.log
```

Scans the file once, reporting matches for any of the three patterns.
Each match's `pattern` field identifies which pattern ID it matched
(e.g. `p1`, `p2`, `p3`). A line that several patterns match is reported
once per pattern, each with that pattern's own `submatches`: the lines
and submatches a pattern gets are exactly the ones a search for it alone
gives, whatever the other patterns are and in whichever order they
come. ripgrep decides this too: it reports only that some pattern
matched, so each pattern is run again alone over the matched lines, not
the whole file; only a line longer than `RX_MAX_LINE_TEXT_BYTES` is read
again from the file for it. More efficient than three separate invocations
because the file is scanned once.

### ripgrep's matching flags

```bash
rx -i "connection reset" /var/log/app.log      # any case
rx -w -e error -e warn /var/log/app.log        # whole words only
rx -F "user[42].name" /var/log/app.log         # brackets and dot are literal
rx -P "timeout(?=\s+after)" /var/log/app.log    # PCRE2 look-ahead
```

Each answer is the one `rg` gives for the same flags. `-P` needs a
ripgrep built with PCRE2 (`rg --pcre2-version` says whether yours is).

rx checks the patterns with `rg` and the same flags before it reads any
file. A pattern that does not compile is a usage error (exit 2), with
the engine's reason: `unclosed group` from the default engine,
`PCRE2: error compiling pattern: missing closing parenthesis` under `-P`.
`-P` with a ripgrep built without PCRE2 is a usage error too, and the
message says so. Both fail even when no file is found to search.
Over HTTP the same flags are query parameters of
[`GET /v1/trace`](../api/endpoints/trace.md#matching-flags), such as
`ignore_case=true`.

### Directory scan with depth control

```bash
rx "connection refused" /var/log/ --no-recursive
```

Searches only files directly in `/var/log/`, skipping subdirectories.
Default behavior recurses the full tree; use `--no-recursive` for
top-level-only scans.

Entries whose name starts with a dot are skipped unless `--hidden`.
Symbolic links are followed when naming their target would be allowed:
a link that leads into a hidden entry (with or without `--search-root`),
or outside every root (with `--search-root`), is not searched and is
listed in `skipped_files` instead.
A link back to a directory the scan is already inside is skipped too,
and so is a second link into a directory the scan has already searched:
each directory is searched once, under its own path when it is reached
directly as well.
See [Symlinks inside a directory search](../concepts/security.md#symlinks-inside-a-directory-search).

A file whose first 8 KiB of text hold a NUL byte is not text: it is not
searched and is listed in `skipped_files`. The rule reads the
decompressed text of a compressed file, so a `.tar.gz` and a compressed
copy of a binary file are skipped like the plain file, and the format
is told by the file's magic bytes, never its name (see
[Compression](../concepts/compression.md#how-rx-decides-what-a-file-is)).
A NUL byte further on is one
more byte of its line, as in `rg --text`: the line keeps its number,
its offset and its whole text, NUL included (`\u0000` in JSON).

A systemd journal (a file that starts with `LPKSHHRH`, whatever its
name) is searched as its text: the line `journalctl --utc -q -o
short-iso-precise` prints for each entry, with line numbers and offsets
in that text, the way a gzip file is searched. A directory search
includes journals. An entry rx cannot read is left out of the text and
the others are searched (see
[`not searched in full`](#skipped-files-and-their-reasons) below and
[Journal files](../concepts/journal-files.md)).

A UTF-8 byte-order mark is three bytes of the file, as in
`rg --encoding=none`: offsets count it, line 1's `line_text` starts with
it (U+FEFF, kept as its three bytes in JSON), as `rx samples` shows
that line, and submatch positions on line 1 count its three bytes. A
pattern anchored with `^` does not match a line that starts with the
mark. rx does not transcode UTF-16: UTF-16 text writes a NUL beside
every ASCII character, so a UTF-16 file, plain or compressed, is not
text and is skipped (`samples` refuses it).

### Skipped files and their reasons

Every path the search passes over, or does not search in full, is
listed in `skipped_files`, and `skip_reasons` (in `--json` and over
HTTP) says why, one `{path, reason}` per path in the same order. The
human output lists each under `Files skipped:`. The reasons:

| Reason | Means |
|---|---|
| `not a text file: …` | the first 8 KiB of the text hold a NUL byte (`… UTF-16 text …` when the text starts with a UTF-16 byte-order mark), or the header of a systemd journal is one rx cannot use (`… a systemd journal rx cannot read: <why>`) |
| `permission denied` | a file, or a subdirectory of a directory being searched, the process may not read; the rest of the tree is still searched |
| `symlink leads outside all search roots`, `symlink leads into a hidden entry; …`, `cannot resolve symlink: …`, `symlink loop: …`, … | a link the walk does not follow (see above) |
| `not a regular file` | a named pipe, a socket or a device, which rx never opens |
| `cannot be read`, `no such file or directory` | any other failure to reach the file; the server's log has the error |
| `decompressing it needs more than 128 MiB at once: …` | a zstd frame that declares a window above 128 MiB (`zstd --long=28` and up, or a single-segment frame of more than 128 MiB of text), or an xz block that declares a dictionary above 128 MiB, in the file's first part: nothing of it is searched (see [Compression](../concepts/compression.md#how-rx-decides-what-a-file-is)); met further on, the file is `not searched in full` (below) |
| `not searched in full: the compressed stream ends early; …` | a truncated gzip, bzip2, xz or zstd stream: the matches before its end are kept |
| `not searched in full: the lines of damaged frames are left out; … (frames 2, 7)` | a seekable zstd file with frames that do not decompress: the matches of every other line are kept |
| `not searched in full: a damaged journal; N entries left out, M not reached; the other entries are searched` | a systemd journal whose reader, in the part of its text the search read, left out N damaged entries and did not reach the M entries after the place where its entry list breaks off: the matches of the entries read are kept, with exact line numbers, and rx logs a `journal_damaged` warning. A search that a `--max-results` cap stops lists the damage it read past, with the counts of the part read; damage after the place where it stopped is not listed, and the journal's line index records the counts of the whole text (`rx index --info`, `GET /v1/index`) |
| `a matched line matches none of the patterns alone, …` | with several patterns, a matched line in the file's first chunk could not be credited to one of them |
| `not searched in full: <reason>; the matches before the failure are kept` | the read failed after some of the file's chunks (a seekable file's batches of 100 frames, a compressed stream's pieces) were searched, `<reason>` being one of the reasons above (`cannot be read`, `decompressing it needs more than 128 MiB at once: …`, `a matched line matches none of the patterns alone, …`, …): the matches of the chunks before the failing one are kept, the rest of the file gives none |
| `not searched in full: the search was interrupted; the matches found before are kept` | `rx trace --json` (without `--signatures`) got a first Ctrl-C or SIGTERM after it began writing its document, which it writes as the search settles, from its first match on: it stopped reading, finished the document with the matches found, and exits 5; every file it did not finish is listed so, with no trace-cache entry. A first signal before the first byte stops the search with nothing printed (exit 5) |
| `the path leads to another file than the one that was checked` | the file was replaced between the check and the read |
| `duplicate_part: the same part of its log chain as NAME, which is searched` | [`rx logs trace`](logs.md#rx-logs-trace) only: another encoding of one part of a log chain (`syslog.3` beside `syslog.3.gz`), whose lines the part searched holds |

A file listed with `not searched in full` can still have matches in
the answer; every other skipped file has none. A reason is one of these
fixed wordings: it never says where a refused link leads or carries an
error's own text (see
[Security](../concepts/security.md#symlinks-inside-a-directory-search)). A file named on the
command line that the process may not read fails the command instead
of being skipped.

A line that is not valid UTF-8 (a stray Latin-1 byte, a character cut
short) is searched as its bytes. Human output prints those bytes, as
`rx samples` does; in `--json` each byte that is not part of a valid
character reads as U+FFFD, the same in `rx samples --json`. Submatch
`start` and `end` count the line's bytes, so on such a line they do not
index the decoded `line_text`.

### Structured output for piping

```bash
rx "5xx" /var/log/nginx/access.log --json --max-results=100 \
    | jq '.matches[] | {file, line: .absolute_line_number, offset}'
```

Produces structured JSON capped at 100 matches. Use `--max-results`
whenever you plan to stream the output downstream — it bounds memory use
and prevents a runaway scan from filling the pipe.

### The matches a capped search returns are arbitrary

Chunks are scanned in parallel and the cap is filled by whichever workers
finish first, so two runs of the same capped search may return different
matches, and they are not necessarily the first N in the file. `rg -mN`
returns the first N because it does not parallelise; rx trades that for
the speed, and the trade is deliberate.

If you need the first N in file order, run without a cap and take the
first N of the result, or use `rg -mN` directly.

rx-python behaves the same way, and stops its workers as soon as the cap
is met — a capped search does not leave a scan of the rest of the file
running in either backend.

### Early-termination on `--max-results`

When `--max-results` is set to a non-zero value, `rx` stops scanning as
soon as the cap is reached:

- **Regular files**: the collector watches per-chunk match counts as
  workers report in. The moment the running total meets the cap, the
  errgroup context is canceled. In-flight ripgrep subprocesses receive
  SIGKILL via `exec.CommandContext`; queued chunks are skipped before
  they spawn rg.
- **Compressed files** (`.gz`, `.bz2`, `.xz`, `.zst`) **and systemd
  journals**: the same semantics apply to the single-stream
  decompressor, or to the journal's text — once the cap is hit, the
  io.Copy feeder to rg is canceled and rg exits.
- **Seekable zstd** (`.zst` with a seek index): frame batches that
  haven't started are skipped; in-flight batches are canceled.

This means `rx trace --max-results=10` on a 100 GB file typically
completes in milliseconds once the first chunk produces matches,
rather than scanning the whole file and truncating at the end. The
total matches returned MAY exceed `--max-results` slightly when
concurrent workers each produce matches past the cap before the
cancel propagates; the response is truncated to the cap before
return so callers always see at most `--max-results` matches.

A match the cap keeps has the whole window `--before` and `--after`
ask for: a worker counts a match against the cap only once ripgrep
has written the lines after it, and a match read while finishing such
a window, or cut by the cap, still appears in the windows around it as
a context line.

### Line numbers, `scanned_files` and the request ID in `--json`

- `absolute_line_number` is `-1` (human output: `?`) for a match a
  capped scan could not number; `relative_line_number` is then the
  line's number within its chunk, not in the file, counted from the
  chunk's first line, so a context line just before the chunk has 0 or
  below. When the absolute number is known, the two are equal. See
  [line number resolution](#line-number-resolution).
- `scanned_files` lists every file searched, the files you named
  included, once any path you gave is a directory; it is empty when
  every path is a file. `files` lists every file searched.
- `files` and `path` keep each path as you typed it; over HTTP they are
  absolute.
- `cli_command` is `null` unless `--signatures` is given (see
  [JSON](#json) under Signatures); an HTTP answer carries one.

### The time of each match

```bash
rx trace -e "ERROR" --time app.log            # each match with the time of its line
rx trace -e "ERROR" --time app.log --json     # each match with time_ms
RX_TIME=1 rx trace -e "ERROR" app.log         # the same as --time
```

With `--time` (or `RX_TIME=1`) every match carries the time of its
line, by the rule a finding's first line gets: the line's own
timestamp, else that of the nearest earlier line with one that starts
at most `RX_TIMESTAMP_LOOKBACK_KB` KiB (64 by default) before it, else
none. It is the value `rx samples` gives the line in
`line_timestamps`, and a finding on the same line has the same
`time_ms`.

- **JSON.** Each match gets a member `time_ms`, the time in
  milliseconds since the Unix epoch, or `null` when the line has none
  (or the file has no timestamp format rx recognises). A file whose
  timestamps carry no zone is read in `RX_LOG_TZ`, as for findings.
  Without times the member is absent: the answer has exactly the
  members it had before `--time` existed. Context lines carry no time.
- **Human output.** The time follows the match on its line, as the log
  writes it (a line written with a zone shows its own clock), with
  milliseconds only when they are not zero; a match without a time
  prints its line as without `--time`. The printed clock and `time_ms`
  can differ: a line stamped `2026-01-15T10:00:05+01:00` prints
  `2026-01-15 10:00:05` and has `time_ms` `1768467605000` (09:00:05
  UTC); a zone-less line under another `RX_LOG_TZ` prints as written
  while `time_ms` is the instant of that clock in the zone:

  ```
  Matches (file:line:offset [pattern]):
    logs/app.log:2:31 [ERROR]  2026-03-02 09:00:01.250
    logs/app.log:5:120 [ERROR]  2026-03-02 09:00:05
    logs/app.log:41:1890 [ERROR]
  ```

- **What it reads.** The times of a file's matches are read when the
  file has been searched: the head of its text for its timestamp format,
  then only around each match (its first bytes, and back over the lines
  before it until a stamped one, at most the lookback). A plain file is
  read where each match lies, a seekable `.zst` by the frames around
  each match. A gzip, bzip2, xz, plain zstd file or a journal is
  decompressed once more, up to its last match. `--json` writes each
  file's matches after that, with their times. A run without times reads
  none of this.
- A file whose text cannot be read again for the times keeps its
  matches: those past the failure have `time_ms` `null`, and one
  `trace_match_times_unreadable` warning names the file and the error.
- The trace cache keeps no time: a cache hit reads the times as a scan
  does, so both answers are equal. A match whose line number is `-1`
  still gets its time, which is read from its byte offset.
- Piped input, a directory and several files take `--time` too; each
  file is read on its own. [`rx logs trace --time`](logs.md#the-time-of-each-match)
  reads the parts of a log chain as one text: a line at the top of a
  part may take its time from the part before it.

### Match with pre/post context

```bash
rx "grep.*failed" /var/log/audit-2026-03.log --samples --before=2 --after=5
```

For each match, also prints the 2 preceding and 5 following lines. In
`--json`, `context_lines` maps each match, keyed `pattern:file:offset`
(`"p1:f1:60"`), to its window in file order, the matched line included;
each entry is `{relative_line_number, absolute_line_number, line_text,
absolute_offset, line_text_truncated}`, where `absolute_offset` is the byte offset of the
line's first byte in the file's text, from a scan and from the trace
cache alike. A window holds at most `--before` lines ahead of its
match and at most `--after` lines past it, each bound on its own, and a
line in that range that matches too is part of it. The lines of a
window are the ones next to its match in the file's text, found by
byte offset, so a window is right even where a capped scan left line
numbers unknown, and whole across the edges of chunks and frames: a
scan, the trace cache and `--no-index` give the same windows. The
context section of the human output prints only lines with a known
number. Without a context
flag every window is just the matched line. Over HTTP the same window
comes from the `context`, `before_context` and `after_context`
parameters of [`GET /v1/trace`](../api/endpoints/trace.md#context-window),
at most 100 lines per side.

### Bypass the cache

```bash
rx "WARN" /var/log/app-2026-03.log --no-cache
```

Skips the trace cache entirely — useful after an edit that keeps the
file's size and mtime on a filesystem whose ctime does not move, or when
debugging cache-related behavior. See
[concepts/caching](../concepts/caching.md) for invalidation rules.

## How it works

### Chunking

A plain file is divided into `size / RX_MIN_CHUNK_SIZE_MB` byte ranges
(20 MB by default, so 40 MB or more gives two), at most
`RX_MAX_SUBPROCESSES` (20), each ending on a newline. A goroutine pool
(`RX_WORKERS`, default the smaller of `NumCPU` and
`RX_MAX_SUBPROCESSES`) consumes these ranges in parallel. At chunk
seams, the boundary is the byte immediately after a `\n`, so no line
is split across workers. See [configuration](../configuration.md).

Each worker spawns a `ripgrep` process scoped to its byte range. Results
are accumulated in per-worker slices and merged at the end — no shared
lock on the hot path. With `--before` or `--after`, a worker also hands
ripgrep that many lines before and after its range, so a match next to
the edge of a chunk has its whole window; a match on those lines
belongs to the chunk beside it, which reports it. A seekable `.zst` is
scanned in batches of frames the same way, and the lines before a
batch usually cost decoding the one frame before it.

### Cache hit path

For a plain file of `RX_LARGE_FILE_MB` (50) or more, and for a
seekable zstd file of 1 MiB or more, `rx` computes a cache key from the
source path, the pattern set and the matching flags. If an entry exists
under `~/.cache/rx/trace_cache/` and the file still has the size, mtime,
inode, device, ctime and fingerprint the entry recorded, that entry is
loaded and reconstructed into a full response without re-scanning. Cache
miss → full scan. A scan with `--max-results` writes no entry. The entry
records the file as it was when the scan was planned, so a log that
grows during a scan is scanned again next time.

### Line number resolution

Each chunk worker counts the newlines it reads, so a scan that runs to
the end numbers every match with its line in the whole file. A scan cut
short by `--max-results` stops some chunks part-way, and a match in a
chunk after one of them has an offset but no line number yet.

- With a line index for the file, `rx` counts forward from the nearest
  checkpoint before such a match, which is cheap.
- Without one, the match keeps `absolute_line_number: -1` (a `?` in
  human output) rather than reading the whole file up to it.
  `rx samples --offsets=…` resolves those offsets in one pass.
- With `--no-index`, `rx` neither reads nor writes an index and counts
  the lines from the start of the file up to the last such match. The
  answer is the one the index gives; only the time to reach it differs.
- From the trace cache, `rx` reads the file again from the nearest
  checkpoint, or from the first byte, and numbers every line it returns.

So an index, the trace cache and `--no-index` never change an answer,
with one exception: a line number that is `-1` without them may be the
true line number with them. Every other field is equal, apart from the
fields that describe how the answer was produced: `request_id`, `time`,
`cli_command` and `file_chunks` (a cache hit reports the chunk count of
the scan that wrote the entry). `-1` means "not computed", and a number
`rx` fills in is always the right one.

A seekable `.zst` is scanned frame by frame, and a capped scan can leave
the matches of a frame unnumbered when an earlier frame was not
scanned. The same three rules apply to its decompressed text: with an
index, the frame table points to the nearest frame before the match
that holds a line break, and only the frames from there are
decompressed; without one the match keeps
`-1`; with `--no-index` the text is decompressed from the first byte.

### Performance characteristics

- **Scales sublinearly** with workers: on a 6.3 GB log a rare literal
  ran 2.80× faster with 4 workers than with 1, 3.18× with 8 and 2.93×
  with 16. Gains flatten past 4-8 workers, because the scan becomes
  bound by memory bandwidth and by the work outside the scan; see
  [Worker scaling](../performance.md#worker-scaling).
- **Regex-heavy patterns** (look-around, nested quantifiers) don't
  benefit as much from extra workers; the compiled automaton becomes
  the bottleneck.
- **Multi-pattern scans** cost roughly 1× plus a small per-pattern
  constant, not N× — `ripgrep` compiles the patterns once into a
  combined matcher.
- **Warm cache hits** return in sub-second time regardless of file size.

## Tips and gotchas

!!! note "Your ripgrep config file does not apply"
    `rx` runs ripgrep with `--no-config`, so a `RIPGREP_CONFIG_PATH`
    that sets `--smart-case` or `--fixed-strings` for your own `rg`
    cannot change an `rx` answer. Pass the matching flag to `rx` instead.

!!! tip "Use `--max-results` with hooks"
    When `--hook-on-match` is set, `rx` requires `--max-results` to be
    set as well. A 1-million-match scan with an uncapped per-match hook
    would flood your webhook endpoint. Without it the command exits 2
    before scanning anything.

!!! note "Hooks on the command line resolve the way they do over HTTP"
    `RX_HOOK_ON_FILE_URL`, `RX_HOOK_ON_MATCH_URL` and
    `RX_HOOK_ON_COMPLETE_URL` configure the same three hooks without a
    flag, and a flag overrides the variable for that run.
    `RX_DISABLE_CUSTOM_HOOKS=true` makes the flags inert and leaves only
    the environment values, which is how an operator pins the targets a
    shared host may call.

    The queue is drained before the process exits, so a webhook that was
    still in flight when the scan finished is still delivered. An
    `on_complete` hook does not fire when the scan itself failed.

!!! warning "Hook URLs are validated"
    `--hook-on-file`, `--hook-on-match` and `--hook-on-complete` go
    through the same SSRF guard as the `hook_on_*` query parameters: the
    scheme must be `http` or `https`, the URL must carry no credentials,
    and the target must not be a loopback, link-local, private or CGNAT
    address. A rejected URL is a usage error and no scan runs. See
    [webhook SSRF protection](../concepts/security.md#webhook-ssrf-protection).

!!! warning "Directory scans can be slow on network mounts"
    `rx trace <dir>` walks the tree, stats every file to decide if it's
    a text file, and skips binary files. On a slow NFS mount this walk
    alone can dominate wall-clock time. Consider narrowing the path
    set or running the command on the host holding the files.

!!! warning "Compressed file paths"
    `rx trace` reads `.gz`, `.bz2`, `.xz` and plain `.zst` files, and
    systemd journals, in single-worker mode — a compressed stream has no
    byte ranges to split, and a journal's text is read from its first
    entry. A seekable `.zst`, written by [`rx compress`](compress.md)
    or by another seekable encoder, is scanned frame-parallel, each
    line whole even where a frame boundary cuts it. Offsets are positions in the decompressed
    text either way. See [concepts/compression](../concepts/compression.md).

!!! note "A very long line is cut"
    A matched or context line longer than `RX_MAX_LINE_TEXT_BYTES`
    (1 MiB by default) comes back with its first bytes only,
    `line_text_truncated: true`, and at most `RX_MAX_SUBMATCHES_PER_LINE`
    submatches (10,000 by default), marked `submatches_truncated: true`.
    Its offset and line number are exact, and so is every other match.
    The human output prints such a line with ` [line truncated]` after
    it. `rx samples --offsets=…` reads the whole line. See
    [long lines](../api/endpoints/trace.md#long-lines).

!!! note "Regex engine is ripgrep"
    Pattern syntax is Rust's `regex` crate as supported by `ripgrep`.
    Flags like `(?i)` (inline case-insensitive) and PCRE syntax with
    `--pcre2`-equivalent alternatives work inside the pattern itself.
    The `rx` CLI itself understands only the flags documented above.

## See also

- [concepts/chunking](../concepts/chunking.md) — how parallel chunking works
- [concepts/caching](../concepts/caching.md) — trace cache layout and invalidation
- [concepts/rules](../concepts/rules.md) — the condition language of `--rule`
- [`rx index`](line-index.md) — build an index for faster line-number resolution
- [`rx samples`](samples.md) — retrieve content around matches
- [api/endpoints/trace](../api/endpoints/trace.md) — same feature over HTTP
- [`rx logs trace`](logs.md#rx-logs-trace) — the same search with rotated logs read as log chains
- [api/webhooks](../api/webhooks.md) — webhook payload shapes
