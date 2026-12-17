# `rx signatures`

List, show and check the [signatures](../concepts/signatures.md) rx
knows, the built-in ones and those of your signature files, and the
[rules](../concepts/rules.md) your files declare
([Signatures: rules](../concepts/signatures.md#rules)); and print a
template file to start from. A rule runs over files with
[`--rule`](trace.md#rules) on `rx` and `rx trace`.

## Synopsis

```text
rx signatures [--group=GROUP] [--tag=TAG] [--json]
rx signatures show ID [--json]
rx signatures check [FILE...]
rx signatures template
```

## Description

rx reads the built-in signatures from its own binary and your
signature files from the first of `RX_SIGNATURES_PATH`,
`$XDG_CONFIG_HOME/rx/signatures/` and `~/.config/rx/signatures/`
([where rx finds signature files](../concepts/signatures.md#where-rx-finds-signature-files)).
Each subcommand loads them when it runs; nothing is kept between runs,
so an edited file counts at the next command.

A problem in a file never stops the command: the file or the signature
it refuses is left out, and the problem is reported with its file, line
and signature id.

## `rx signatures`

Lists the signatures group by group, in group order. Each group's line
gives the number of its signatures that run, and `opt-in` when none of
them is in the default set. Each row gives the id, the level, the kind,
where the signature is defined (`built-in` or `file:line`) and its
marks:

| Mark | Meaning |
|---|---|
| `overrides` | a user signature that replaces the built-in of the same id |
| `masked` | `redact: true`: with masking on (`--mask-secrets` on `rx trace` and `rx serve`, or `RX_MASK_SECRETS=1`), what it matches is masked in the text of every finding and in the findings cache ([Masking](../concepts/signatures.md#masking)); masking is off by default |
| `opt-in` | `default: false`: it runs only when a selection names it |
| `needs --time` | its measure (`density`, `time-gap`, `time-backwards`, `unprefixed`) reads every line's timestamp: in the default set it runs only when the run reads times (`--time` on `rx trace` and `rx scan`, or `RX_TIME=1`; `rx serve` always does); a selection that names it runs it in any run, its findings without times unless the run reads them ([Times on request](../concepts/signatures.md#times-on-request)) |
| `disabled by file:line` | a built-in a user file switched off with `disable` |
| `replaced by a refused definition (file:line)` | a built-in whose id a user definition took and was refused: neither runs |

A group's line counts its active signatures and, after them, how many
of the rows under it are disabled or replaced built-ins (`structure  8
signatures, 1 disabled`), so the number reads with the rows below it.
When your files declare rules, a `Rules` section follows the groups:
one row per loaded rule, in load order, with its id, level, where it is
defined and its condition in canonical form, cut to 60 characters with
`...` (`rx signatures show ID` prints it whole). Without rules there is
no such section. Then come the errors, the search path with the number of files found
on it, a `Secrets:` line: whether `RX_MASK_SECRETS` turns masking
on for `rx trace` and `rx serve` run without `--mask-secrets`, and a
`Times:` line: whether `RX_TIME` makes `rx trace` and `rx scan` read
times, and so run the signatures marked `needs --time` in the default
set, when they run without `--time`.

```bash
rx signatures
```

```text
traceback  8 signatures
  python-traceback         critical  block    /home/me/.config/rx/signatures/team.yml:27  overrides
  java-exception           high      block    built-in
  …
secret  16 signatures
  aws-access-key           high      regex    built-in                                    masked
  …
structure  8 signatures, 1 disabled
  long-line                low       measure  built-in
  unprefixed-run           info      measure  built-in                                    needs --time
  …
  blank-run                info      run      built-in                                    disabled by /home/me/.config/rx/signatures/team.yml:1
billing  2 signatures
  invoice-failed           high      regex    /home/me/.config/rx/signatures/team.yml:8
  slow-invoice             medium    regex    /home/me/.config/rx/signatures/team.yml:19  opt-in

Rules (1)
  invoice-then-burst  high  /home/me/.config/rx/signatures/team.yml:40  SEQUENCE(invoice-failed, ..10m, billing-burst)

Errors (1)
  /home/me/.config/rx/signatures/draft.yml:6: refund-spike: regex: error parsing regexp: missing closing ): `(refund`

Search path: /home/me/.config/rx/signatures (2 files)
Secrets: shown; --mask-secrets or RX_MASK_SECRETS=1 masks what the signatures marked masked find
Times: not read; --time or RX_TIME=1 reads them and runs the signatures marked needs --time in the default set
```

With `RX_TIME=1` the last line reads `Times: read (RX_TIME); the
default set runs the signatures marked needs --time`.

A group without a signature to list is left out. The example is
shortened at each `…`: the built-in signatures are 70, listed with their
definitions in [Built-in signatures](../reference/signatures.md).

### Flags

| Flag | Default | Description |
|---|---|---|
| `--group` | — | List only this group's signatures, and no rule; an unknown group exits 2 with close names |
| `--tag` | — | List only the signatures and the rules with this tag; a tag no signature or rule has exits 2 with close names |
| `--json` | `false` | One JSON document: `signatures`, `rules`, `groups`, `levels`, `errors`, `search_path` and `files` |

In `--json`, each signature carries every field of its definition with
the defaults applied, `kind`, `keywords` (the keyword clauses, a list of
lists), `keywords_declared`, `line_pass`, `needs_every_line_time`
(true for a signature marked `needs --time`), `source` (`{"builtin": true}`
or `{"file": …, "line": …}`), `overrides`, `disabled_by` (`null` or
`{"file": …, "line": …}`), and one of `regex`, `block`, `run` and
`measure` (the others `null`). A block always lists its rules under
`states`, the simple form compiled. Each group carries `name`,
`description`, `order`, `count` (its signatures that run) and
`builtin`; each error `file`, `line`, `id` and `message`. `rules` lists
every loaded rule (`[]` when none; `--group` lists none, `--tag` those
with the tag), each with `id`, `name`, `description`, `level`, `tags`,
`links`, `metadata`, `condition` (canonical), `signatures` (the ids the
condition names, in catalogue order), `needs_times` (the condition
compares times), `source` (`{"file": …, "line": …}`) and `examples`:

```json
{
  "id": "invoice-then-burst",
  "name": "A failed invoice, then a burst",
  "description": "A burst of billing lines within ten minutes of a failed invoice.",
  "level": "high",
  "tags": [],
  "links": [],
  "metadata": {},
  "condition": "SEQUENCE(invoice-failed, ..10m, billing-burst)",
  "signatures": ["invoice-failed", "billing-burst"],
  "needs_times": true,
  "source": {"file": "/home/me/.config/rx/signatures/team.yml", "line": 40},
  "examples": {"match": [], "no_match": []}
}
```

```bash
rx signatures --group=billing --json
```

```json
{
  "signatures": [
    {
      "id": "invoice-failed",
      "name": "Invoice failed",
      "group": "billing",
      "description": "An invoice the billing service could not create.",
      "tags": ["invoices"],
      "level": "high",
      "links": [],
      "metadata": {},
      "default": true,
      "redact": false,
      "kind": "regex",
      "keywords": [["invoice "], [" failed"]],
      "keywords_declared": false,
      "line_pass": false,
      "needs_every_line_time": false,
      "source": {"file": "/home/me/.config/rx/signatures/team.yml", "line": 8},
      "overrides": false,
      "disabled_by": null,
      "examples": {"match": ["2026-01-02 10:00:00 ERROR invoice 812 failed: card expired"], "no_match": ["2026-01-02 10:00:01 INFO invoice 813 sent"]},
      "regex": {"regex": "\\binvoice \\d+ failed\\b", "not": null, "capture": 0, "entropy": null, "validate": null},
      "block": null,
      "run": null,
      "measure": null
    }
  ],
  "groups": [{"name": "billing", "description": "Events of the billing service.", "order": 12, "count": 2, "builtin": false}],
  "levels": ["info", "low", "medium", "high", "critical"],
  "errors": [{"file": "/home/me/.config/rx/signatures/draft.yml", "line": 6, "id": "refund-spike", "message": "regex: error parsing regexp: missing closing ): `(refund`"}],
  "search_path": ["/home/me/.config/rx/signatures"],
  "files": ["/home/me/.config/rx/signatures/draft.yml", "/home/me/.config/rx/signatures/team.yml"]
}
```

(The example is shortened: the real output lists `slow-invoice` too and
puts each list item on its own line.)

## `rx signatures show`

Prints one signature: comment lines with its source, its marks, its
keyword clauses (derived from the anchor or declared), whether it runs
in the [line pass](../concepts/signatures.md#keywords-and-the-gate),
whether it needs every line's time (and so runs in the default set only
with `--time` or `RX_TIME=1`), the key its findings are cached under,
and whether its examples ran; then
its definition as YAML with every
default filled in. The output is a valid definition: placed under
`signatures:` in a file of your own, it loads into the same signature.

```bash
rx signatures show invoice-failed
```

```text
# source: /home/me/.config/rx/signatures/team.yml:8
# keywords (derived): [invoice ] AND [ failed]
# line pass: no
# needs every line's time: no
# cache key: 3b8e5f0c9a1d47e2b6c0f9a8d7e6c5b4a3f2e1d0c9b8a7f6e5d4c3b2a1f0e9d8
# examples: 1 match, 1 no_match, all pass
id: invoice-failed
name: Invoice failed
group: billing
description: An invoice the billing service could not create.
tags: [invoices]
level: high
links: []
metadata: {}
default: true
redact: false
regex: '\binvoice \d+ failed\b'
capture: 0
examples:
  match:
    - '2026-01-02 10:00:00 ERROR invoice 812 failed: card expired'
  no_match:
    - 2026-01-02 10:00:01 INFO invoice 813 sent
```

The members of one clause are separated by commas; a line must hold a
member of every clause (`AND`) before the anchor is tried on it. A
disabled built-in is shown with `# disabled by file:line`.

The cache key is the one a scan with the current settings stores the
signature's findings under in the
[findings cache](../concepts/caching.md#findings). It changes when the
signature's matching part changes, when `RX_SIGNATURES_LINE_BYTES`,
`RX_FINDINGS_MAX_PER_SIGNATURE`, `RX_TIMESTAMP_LOOKBACK_KB` or
`RX_LOG_TZ` changes, when `RX_MASK_SECRETS` turns masking on or off,
and, with masking on, when any redacting signature changes; its name,
description, group and the other descriptive fields do not change it.

| Flag | Default | Description |
|---|---|---|
| `--json` | `false` | The signature as one JSON object, as `rx signatures --json` lists it |

An id no signature or rule has exits 2 and lists close names; an id
whose every definition was refused exits 2 and repeats the errors.

With a rule's id, `show` prints the rule: comment lines with its
source, the signatures its condition names (by id, in catalogue order),
whether it needs times (a condition with a time distance cannot be
evaluated on a file without timestamps) and whether its examples ran;
then its definition as YAML with the defaults filled in and the
condition in canonical form. Placed under `rules:` in a file of your
own, it loads into the same rule. `--json` prints the rule as
`rx signatures --json` lists it.

```bash
rx signatures show invoice-then-burst
```

```text
# source: /home/me/.config/rx/signatures/team.yml:40
# signatures: invoice-failed, billing-burst
# needs times: yes (a file without timestamps cannot be evaluated)
# examples: none
id: invoice-then-burst
name: A failed invoice, then a burst
description: A burst of billing lines within ten minutes of a failed invoice.
level: high
tags: []
links: []
metadata: {}
condition: SEQUENCE(invoice-failed, ..10m, billing-burst)
```

## `rx signatures check`

Loads signature files and reports every problem: one line per error
and per warning, in the form `file:line: id: error: message`, then a
summary. Two bad links of one signature are two lines, and so are two
bad tags or two short keywords. With `FILE` arguments (files or directories) it loads only
those, plus the built-ins (for overrides and groups); without, it loads
the search path. A `FILE` that does not exist is an error.

```bash
rx signatures check ~/.config/rx/signatures/
```

```text
/home/me/.config/rx/signatures/draft.yml:6: refund-spike: error: regex: error parsing regexp: missing closing ): `(refund`
/home/me/.config/rx/signatures/draft.yml:21: refund-late: error: examples: match example 1 gives no finding
/home/me/.config/rx/signatures/team.yml:48: refund-then-burst: error: examples: no_match example 1 is matched, its first finding on line 1
examples: checked
2 files, 3 signatures, 1 rule: 3 errors, 0 warnings
Error: The signature files have 3 errors
```

The summary counts the files, the user signatures and the rules that
loaded, then the errors and the warnings; the rule count is always
there, `0 rules` when no file declares one.

A warning leaves the signature in use and the exit code 0. There are
two:

- `no keywords: runs in the line pass`, for a signature with an anchor
  from which no keyword clause could be derived: it works, and is tested
  on every line.
- `costly long-line window: …`, for a `long-line` measure whose `window`
  is above 1000: each line is compared with `2 × window` neighbor
  lengths.

[What a signature costs](../concepts/signatures.md#what-a-signature-costs)
explains it, and the cost of a redacting anchor that this check does
not analyse.

```text
/home/me/.config/rx/signatures/team.yml:12: wide-lines: warning: costly long-line window: 5000 compares each line with 10,000 neighbor lengths; above 1000 the scan slows with the window
examples: checked
1 file, 1 signature, 0 rules: 0 errors, 1 warning
```

Every signature's examples run
through the scan engine: a `match` text that gives no finding, or a
`no_match` text that gives one, is an error of that signature
(`examples: match example 1 gives no finding`), which is then refused.
Every rule's examples run too: each text is scanned for the signatures
the condition names and the condition is evaluated; a `match` text it
does not make true (`examples: match example 1 is not matched`), a
`no_match` text it makes true, or a text without timestamps for a
condition that compares times (`examples: match example 1: the file has
no timestamps, and the rule compares times`) is an error of that rule,
which is then refused. The output says `examples: checked`.

Use it in CI before you ship a signature file:

```bash
rx signatures check team-signatures.yml
```

## `rx signatures template`

Prints a commented signature file with one signature of each kind and
every field explained, and a `rules:` part with one rule over two of
those signatures, its examples included. It loads without errors:

```bash
rx signatures template > ~/.config/rx/signatures/mine.yml
rx signatures check ~/.config/rx/signatures/mine.yml
```

## Exit codes

| Code | When |
|---:|---|
| 0 | Success; for `check`, no error (warnings allowed) |
| 1 | `check` found an error |
| 2 | Usage error: an unknown flag or subcommand, `show` without an id, an unknown id (of a signature or a rule), group or tag |

The [global flags](index.md#global-flags) are accepted;
`--search-root` does not apply to signature files, which come from the
environment.

## See also

- [Signatures](../concepts/signatures.md) — the model and the file format
- [Rules](../concepts/rules.md) — the condition language of a rule
- [Configuration](../configuration.md#signatures) — `RX_SIGNATURES_PATH`
