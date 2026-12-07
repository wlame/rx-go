package sigscan

import "github.com/wlame/rx-go/internal/rules"

// RuleFindings are the findings of a scan, by signature id, as
// rules.Evaluator reads them. Convert them once per file, however many
// rules are evaluated over it.
//
// The order of each list is kept, so a rules.BoundTerm leads back to the
// scan's own finding: bySignature[term.Signature].Findings[term.Index].
func RuleFindings(bySignature map[string]*SignatureResult) map[string]rules.SignatureFindings {
	out := make(map[string]rules.SignatureFindings, len(bySignature))
	for id, result := range bySignature {
		findings := make([]rules.Finding, len(result.Findings))
		for i := range result.Findings {
			f := &result.Findings[i]
			findings[i] = rules.Finding{
				StartLine: f.StartLine, EndLine: f.EndLine,
				StartOffset: f.StartOffset, EndOffset: f.EndOffset,
				TimeMS: f.TimeMS,
			}
		}
		out[id] = rules.SignatureFindings{Findings: findings, Count: result.Count}
	}
	return out
}
