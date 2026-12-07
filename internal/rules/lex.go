package rules

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// tokenKind is what a token is.
type tokenKind int

const (
	// tokenWord is any word without a meaning of its own: an operand, a
	// number, a distance or a range.
	tokenWord tokenKind = iota
	tokenComma
	tokenNot
	tokenAnd
	tokenOr
	// The words of the functions.
	tokenOf
	tokenAll
	tokenOne
	tokenSequence
	tokenWithin
	tokenCount
	// The markers of the file.
	tokenStart
	tokenEnd
	// The brackets. ( ) groups, and holds the arguments of a function
	// written by name; [ ] is SEQUENCE; { } is WITHIN.
	tokenRoundOpen
	tokenRoundClose
	tokenSquareOpen
	tokenSquareClose
	tokenCurlyOpen
	tokenCurlyClose
)

// token is one token: its kind, its text as written, and where it
// stands.
type token struct {
	kind tokenKind
	text string
	at   Span
}

// spelling is one way to write a token.
type spelling struct {
	text string
	kind tokenKind
}

// symbols are the spellings that are not words, longest first, so that
// && is one token and not two.
var symbols = []spelling{
	{"&&", tokenAnd},
	{"||", tokenOr},
	{"&", tokenAnd},
	{"|", tokenOr},
	{"∧", tokenAnd},
	{"∨", tokenOr},
	{"!", tokenNot},
	{"¬", tokenNot},
	{"(", tokenRoundOpen},
	{")", tokenRoundClose},
	{"[", tokenSquareOpen},
	{"]", tokenSquareClose},
	{"{", tokenCurlyOpen},
	{"}", tokenCurlyClose},
	{",", tokenComma},
}

// keywords are the words with a meaning, in lower case; a condition may
// write them in any case.
var keywords = map[string]tokenKind{
	"not":      tokenNot,
	"and":      tokenAnd,
	"or":       tokenOr,
	"of":       tokenOf,
	"all":      tokenAll,
	"one":      tokenOne,
	"sequence": tokenSequence,
	"within":   tokenWithin,
	"count":    tokenCount,
	"start":    tokenStart,
	"end":      tokenEnd,
}

// reservedForLater is the word a later version of the language will give
// a meaning (BY, the join key). Meeting it is an error, so no condition
// written today changes its meaning then.
const reservedForLater = "by"

// isWordByte reports whether b belongs to a word: an ASCII letter or
// digit, or one of the marks - . : _. So a kebab-case id
// (out-of-memory), a prefixed operand (group:secret), a distance (500ms)
// and a range (20..50) are each one word; which of them a word is
// depends on where it stands, and the parser decides. Because - belongs
// to words, it is never an operator.
func isWordByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || isDigit(b) ||
		b == '-' || b == '.' || b == ':' || b == '_'
}

// isDigit reports whether b is an ASCII digit.
func isDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

// tokens cuts a text into tokens, left to right, in one pass. White
// space only separates tokens. It refuses a character that is no part of
// the language, and the word kept for a later version.
func tokens(text string) ([]token, error) {
	var out []token
	// INVARIANT: at stands at the start of a character. Every step moves
	// it by whole characters: a symbol, a word of ASCII bytes, or one
	// character's UTF-8 length.
	for at := 0; at < len(text); {
		rest := text[at:]
		c, size := utf8.DecodeRuneInString(rest)
		if unicode.IsSpace(c) {
			at += size
			continue
		}
		t, ok := symbolToken(rest, at)
		if !ok {
			t, ok = wordToken(rest, at)
		}
		if !ok {
			return nil, errorAt(Span{at, at + size},
				"%s is not part of a condition: write names, AND, OR, NOT (or & | !), brackets and commas", quoteCharacter(c))
		}
		if strings.EqualFold(t.text, reservedForLater) {
			return nil, errorAt(t.at, "%s is reserved for a later version", strings.ToUpper(t.text))
		}
		out = append(out, t)
		at = t.at.End
	}
	return out, nil
}

// symbolToken is the symbol that rest, which starts at byte at of the
// text, starts with.
func symbolToken(rest string, at int) (token, bool) {
	for _, s := range symbols {
		if strings.HasPrefix(rest, s.text) {
			return token{s.kind, s.text, Span{at, at + len(s.text)}}, true
		}
	}
	return token{}, false
}

// wordToken is the word that rest, which starts at byte at of the text,
// starts with: a keyword or operator when it is one, else a plain word.
func wordToken(rest string, at int) (token, bool) {
	size := 0
	for size < len(rest) && isWordByte(rest[size]) {
		size++
	}
	if size == 0 {
		return token{}, false
	}
	word := rest[:size]
	// A word that is no keyword gives the map's zero value, tokenWord.
	return token{keywords[strings.ToLower(word)], word, Span{at, at + size}}, true
}
