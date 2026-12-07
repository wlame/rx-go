package signatures

import (
	"fmt"

	"github.com/wlame/rx-go/internal/rules"
)

// ResolveCondition finds the signatures that every operand of a rule's
// condition names, as a word of a selection names them: an id first,
// then a group, then a tag; group:x and tag:x name only a group or a
// tag.
//
// It returns a *rules.Error at the first operand, in written order, that
// names no active signature. Its Cause is the *SelectionError a selection
// gives for the word: an unknown word (with close names), or a disabled
// or refused signature (with the reason). A group or a tag whose every
// signature is disabled names none either.
func (c *Catalogue) ResolveCondition(cond *rules.Condition) (*rules.Resolved, error) {
	out := &rules.Resolved{}
	named := map[string]bool{}
	for _, term := range cond.Terms() {
		for _, operand := range term.Operands {
			ids, err := c.operandIDs(operand)
			if err != nil {
				return nil, err
			}
			for _, id := range ids {
				named[id] = true
			}
			out.Operands = append(out.Operands, rules.ResolvedOperand{
				Term: term.Number, Operand: operand, SignatureIDs: ids,
			})
		}
	}
	for _, s := range c.signatures {
		if named[s.ID] {
			out.SignatureIDs = append(out.SignatureIDs, s.ID)
		}
	}
	return out, nil
}

// operandIDs are the ids of the active signatures an operand names, one
// or more, in catalogue order.
func (c *Catalogue) operandIDs(operand rules.Operand) ([]string, error) {
	word := operand.Word()
	// A condition never holds the words all and default (its parser
	// refuses them), so the choice of times, which only default looks at,
	// changes nothing here.
	sigs, err := c.wordSignatures(word, false, TimesWanted)
	if err == nil && len(sigs) == 0 {
		err = &SelectionError{Word: word, Reason: fmt.Sprintf("%s names no active signature", word)}
	}
	if err != nil {
		return nil, &rules.Error{At: operand.At, Message: err.Error(), Cause: err}
	}
	ids := make([]string, len(sigs))
	for i, s := range sigs {
		ids[i] = s.ID
	}
	return ids, nil
}
