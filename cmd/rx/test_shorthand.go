package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// goTestShorthandPrefix is the start of the shorthand letters pflag
// skips: it takes a word whose letters, at the place a shorthand is
// read, start with "test." for one of Go's own test flags (`-test.v`)
// and drops the rest of the word without a word of its own. rx has no
// such flags, so expandTestShorthands makes pflag read that place like
// any other.
const goTestShorthandPrefix = "test."

// expandTestShorthands returns args with each word pflag would skip
// rewritten, or the error pflag gives for an unknown shorthand.
//
// It walks args the way pflag parses them for the command they name
// (root.Find, the lookup cobra itself makes before parsing): "--" ends
// the flags; a long flag that takes a value and has no "=" takes the
// next word; a shorthand word is read letter by letter, a letter whose
// flag takes no value going on to the next letter, and one that takes a
// value taking the rest of the word (or the next word). At a letter
// where the rest of the word starts with "test.":
//
//   - the command has no `-t`: the error is pflag's, `unknown shorthand
//     flag: 't' in -<the rest of the word>`, which main prints and maps
//     to exit 2;
//   - the command has a `-t`: the word becomes the letters before it
//     (`-i`) and `--<name of t>=<value>` for a `-t` that takes a value,
//     or `--<name of t>` and `-<the letters after t>` for one that does
//     not, which pflag reads as it would have read the word without the
//     skip.
//
// The walk stops, leaving the rest unchanged, at anything pflag refuses
// on its own (an unknown flag, `-h`): pflag then names that first.
func expandTestShorthands(root *cobra.Command, args []string) ([]string, error) {
	cmd, _, err := root.Find(args)
	if err != nil || cmd.DisableFlagParsing {
		return args, nil
	}
	// InheritedFlags merges the persistent flags of the command's parents
	// into cmd.Flags(), as cobra does before it parses.
	_ = cmd.InheritedFlags()
	flags := cmd.Flags()

	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		word := args[i]
		switch {
		case word == "--":
			return append(out, args[i:]...), nil
		case strings.HasPrefix(word, "--"):
			out = append(out, word)
			name, _, hasValue := strings.Cut(word[2:], "=")
			flag := flags.Lookup(name)
			if flag == nil {
				return append(out, args[i+1:]...), nil
			}
			if !hasValue && flag.NoOptDefVal == "" && i+1 < len(args) {
				i++
				out = append(out, args[i])
			}
		case len(word) > 1 && word[0] == '-':
			words, takesNext, stop, err := expandShorthandWord(flags, word)
			if err != nil {
				return nil, err
			}
			out = append(out, words...)
			if stop {
				return append(out, args[i+1:]...), nil
			}
			if takesNext && i+1 < len(args) {
				i++
				out = append(out, args[i])
			}
		default:
			out = append(out, word)
		}
	}
	return out, nil
}

// expandShorthandWord reads one shorthand word (`-abc`) as pflag does
// and returns the words it stands for (the word itself unless pflag
// would skip part of it), whether its last letter takes the next word
// as its value, whether the walk must stop (pflag refuses a letter on
// its own), and pflag's error for an unknown `-t` at a skipped place.
func expandShorthandWord(flags *pflag.FlagSet, word string) (words []string, takesNext, stop bool, err error) {
	letters := word[1:]
	for len(letters) > 0 {
		if strings.HasPrefix(letters, goTestShorthandPrefix) {
			return expandSkippedPlace(flags, word, letters)
		}
		flag := flags.ShorthandLookup(letters[:1])
		switch {
		case flag == nil:
			// Unknown, or -h: pflag answers it itself.
			return []string{word}, false, true, nil
		case len(letters) > 2 && letters[1] == '=':
			// -f=value
			return []string{word}, false, false, nil
		case flag.NoOptDefVal != "":
			// A letter that takes no value: go on to the next one.
			letters = letters[1:]
		case len(letters) > 1:
			// -fvalue
			return []string{word}, false, false, nil
		default:
			// -f value
			return []string{word}, true, false, nil
		}
	}
	return []string{word}, false, false, nil
}

// expandSkippedPlace rewrites the place of word where the letters left,
// rest, start with "test.": pflag's error when `-t` is unknown, else
// the letters read before it and `-t` spelled out by its long name.
func expandSkippedPlace(flags *pflag.FlagSet, word, rest string) (words []string, takesNext, stop bool, err error) {
	flag := flags.ShorthandLookup("t")
	if flag == nil {
		return nil, false, false, fmt.Errorf("unknown shorthand flag: %q in -%s", 't', rest)
	}
	if before := word[1 : len(word)-len(rest)]; before != "" {
		words = append(words, "-"+before)
	}
	switch {
	case len(rest) > 2 && rest[1] == '=':
		return append(words, "--"+flag.Name+"="+rest[2:]), false, false, nil
	case flag.NoOptDefVal != "":
		// The letters after t are read as a shorthand word of their
		// own, skipped places included.
		after, takesNext, stop, err := expandShorthandWord(flags, "-"+rest[1:])
		return append(append(words, "--"+flag.Name), after...), takesNext, stop, err
	default:
		return append(words, "--"+flag.Name+"="+rest[1:]), false, false, nil
	}
}
