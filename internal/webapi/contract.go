package webapi

// ContractVersion is the version of the HTTP wire contract this backend
// speaks, as MAJOR.MINOR.
//
// It is reported by GET /health and is how a client decides whether it can
// talk to this server at all:
//
//   - Bump the MINOR for an additive change: a new field, a new endpoint,
//     a new optional parameter. Existing clients keep working.
//   - Bump the MAJOR for a breaking change: a renamed or removed field, a
//     changed meaning, a changed status code. Clients that do not know the
//     major must refuse to run.
//   - A status may change with a MINOR bump when the old answer was a
//     defect on a request that could not usefully succeed (a size that
//     made the server hold too much, a task that could only fail later);
//     such a change gets a changelog entry as well. Any other changed
//     status is a MAJOR bump.
//
// rx-python declares its own value (`src/rx/contract.py`). While rx-python
// is paused, a bump here is a row in ../tickets/PARITY-DEBT.md rather than
// a change there. `rx-viewer` reads it from /health and refuses a major it
// does not know.
//
// 2.1 added, with no other change: the journal section of the index
// answers (journal in GET /v1/index and in an index task's result), the
// reason a file of a tree listing is not text (not_text_reason in
// GET /v1/tree), and the chain check entries_overlap (a reason code of
// GET /v1/logs/chain). Added since, without a bump, as the additive rule
// allows: cli_command_note in GET /v1/findings.
//
// 2.2 capped the frame_size of POST /v1/compress at 128 MiB (a larger
// size answers 422 where it started a task) and reads it by its
// documented grammar only (another spelling answers 400).
//
// 2.3 added needs_every_line_time to each signature of
// GET /v1/signatures, and rules to its body. The document also describes
// rules and rule_results of the trace answer, which only the command line
// gives.
const ContractVersion = "2.3"
