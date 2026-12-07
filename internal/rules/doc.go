// Package rules is the condition language of rules.
//
// A rule is a condition over the findings of several signatures:
// applied to one file it answers yes or no. This package reads a
// condition's text into a checked tree, prints the tree back in one
// canonical form, and evaluates it over the findings of one file. It
// reads no file and knows no catalogue.
//
//	aws-access-key | {slack-token, pii, 100} | [out-of-memory, ..1h, disk-full]
//
// reads as: the key; or a Slack token and personal data within 100 lines
// of each other; or a full disk at most an hour after an out-of-memory
// kill. Its canonical form is
//
//	aws-access-key OR WITHIN(slack-token, pii, ..100) OR SEQUENCE(out-of-memory, ..1h, disk-full)
//
// The language:
//
//   - Operands are selection words, as --signatures takes them: an id, a
//     group, a tag, group:x, tag:x.
//   - NOT, AND, OR (any case), or ! ¬, & && ∧, | || ∨; NOT binds
//     tightest, OR loosest.
//   - ( ) groups; [ … ] is SEQUENCE(…); { … } is WITHIN(…).
//   - SEQUENCE, WITHIN, COUNT, K OF, ALL OF, ONE OF.
//   - Distances in lines (50), bytes (18KB) or time (500ms); ranges
//     20..50, 20.., ..50, and a bare 50 for at most 50.
//   - START and END, the start and the end of the file, as the first and
//     the last term of a SEQUENCE: [START, 1h.., a].
//
// Compile reads and checks a condition; Condition.Canonical prints it;
// Error.Render points at a fault; an Evaluator answers it for one file,
// with the first match or the file's error. The operands are resolved against a
// catalogue by signatures.Catalogue.ResolveCondition: this package is
// imported by internal/signatures and never imports it, so the loader of
// signature files can compile the conditions it reads.
package rules

// The limits of a condition. Each is an error, never a cut.
const (
	// MaxConditionBytes is the longest condition text, in bytes. A longer
	// text is refused before it is read.
	MaxConditionBytes = 4096
	// MaxFunctionTerms is the most terms one function may have.
	MaxFunctionTerms = 64
	// MaxNestingDepth is how deep brackets and NOT may nest. It bounds
	// the parser's recursion, so no text can exhaust the stack.
	MaxNestingDepth = 64
)
