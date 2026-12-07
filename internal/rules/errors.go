package rules

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Span is a place in a condition's text: the bytes Start..End, counted
// from the first byte of the text, End not included. An empty span
// (Start == End) points between two bytes, as the end of the text does.
type Span struct {
	Start, End int
}

// to is the span from the start of s to the end of last.
func (s Span) to(last Span) Span {
	return Span{s.Start, last.End}
}

// Error is a condition that cannot be taken: what is wrong, as a
// sentence a user can act on, and where in the condition's text.
//
// Go note: every function of this package that fails returns an error
// whose concrete type is *Error; a caller that wants the place asks for
// it with errors.As.
type Error struct {
	// At is the place in the condition's text the error is about.
	At Span
	// Message says what is wrong there.
	Message string
	// Cause is the error this one reports, when another package found it:
	// the *signatures.SelectionError of an operand that names nothing.
	// Nil for a fault of the language.
	Cause error
	// unreadDistance is true when a word does not read as a distance, as
	// against a range that reads and does not fit.
	unreadDistance bool
}

// Error is the sentence, without the place.
func (e *Error) Error() string { return e.Message }

// Unwrap gives Cause to errors.Is and errors.As.
func (e *Error) Unwrap() error { return e.Cause }

// errorAt is an *Error at a place, its sentence formatted as by
// fmt.Sprintf.
func errorAt(at Span, format string, args ...any) *Error {
	return &Error{At: at, Message: fmt.Sprintf(format, args...)}
}

// Render is the message, then the line of text that holds the error's
// start, then carets under the bytes the error is about, both lines
// indented by two spaces:
//
//	expected AND, OR or ), found the end of the condition
//	  a AND (b
//	          ^
//
// text is the condition the error came from. Columns count characters,
// and tabs are shown as spaces, so the carets stand under the place in a
// terminal.
func (e *Error) Render(text string) string {
	start := clampToCharacter(text, e.At.Start)
	lineStart := strings.LastIndexByte(text[:start], '\n') + 1
	lineEnd := len(text)
	if at := strings.IndexByte(text[start:], '\n'); at >= 0 {
		lineEnd = start + at
	}
	end := clampToCharacter(text, min(max(e.At.End, start), lineEnd))
	column := utf8.RuneCountInString(text[lineStart:start])
	width := max(1, utf8.RuneCountInString(text[start:end]))
	return e.Message +
		"\n  " + strings.ReplaceAll(text[lineStart:lineEnd], "\t", " ") +
		"\n  " + strings.Repeat(" ", column) + strings.Repeat("^", width)
}

// Position is the line and the column of the error's start in text, the
// condition it came from: both counted from 1, the column in characters.
func (e *Error) Position(text string) (line, column int) {
	before := text[:clampToCharacter(text, e.At.Start)]
	lineStart := strings.LastIndexByte(before, '\n') + 1
	return strings.Count(before, "\n") + 1, utf8.RuneCountInString(before[lineStart:]) + 1
}

// clampToCharacter is at moved back to the start of the character it
// falls in, and to the text's end when past it, so a slice at it never
// splits a character.
func clampToCharacter(text string, at int) int {
	at = min(at, len(text))
	for at > 0 && at < len(text) && !utf8.RuneStart(text[at]) {
		at--
	}
	return at
}

// quoteCharacter writes one character in single quotes for a message. A
// character with no shape of its own (a control character, a combining
// mark, an invisible filler) is written by its number, \u{301}, so it
// cannot disturb the message around it.
func quoteCharacter(c rune) string {
	switch {
	case c == 0:
		return `'\0'`
	case c == '\'' || c == '\\':
		return `'\` + string(c) + `'`
	case unicode.IsPrint(c) && !unicode.In(c, shapeless...):
		return "'" + string(c) + "'"
	}
	return fmt.Sprintf(`'\u{%x}'`, c)
}

// shapeless are the characters unicode.IsPrint calls printable that show
// nothing on their own: the marks that join the character before them,
// and the fillers a font may leave out.
var shapeless = []*unicode.RangeTable{
	unicode.Mn, unicode.Me, unicode.Other_Grapheme_Extend, unicode.Other_Default_Ignorable_Code_Point,
}
