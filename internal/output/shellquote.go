package output

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Quote returns a shell-safe rendition of arg, matching Python's
// shlex.quote exactly.
//
// Algorithm, verbatim from Python's stdlib:
//  1. Empty string → "”" (two single quotes).
//  2. If every character is in the "safe" set
//     [A-Za-z0-9@%+=:,./_-], return arg unmodified.
//  3. Otherwise wrap in single quotes, replacing every embedded '
//     with the sequence '"'"' — closes the single-quoted string,
//     opens a double-quoted one containing just one ', then re-opens
//     the single-quoted string.
//
// Example: Quote("it's a test") → `'it'"'"'s a test'`.
//
// Go parity with Python: the regex used by Python's shlex is
// re.compile(r'[^\w@%+=:,./-]', re.ASCII).search — with re.ASCII, \w
// is just [A-Za-z0-9_]. We inline that test below to stay dependency-free.
func Quote(arg string) string {
	if arg == "" {
		return "''"
	}
	if hasOnlySafeChars(arg) {
		return arg
	}
	// Replace every ' with '"'"' then wrap the whole thing in '...'.
	return "'" + strings.ReplaceAll(arg, "'", `'"'"'`) + "'"
}

// hasOnlySafeChars reports whether every rune in arg is in the POSIX
// "safe" character set used by shlex.quote: ASCII letters, digits,
// underscore, and the literal punctuation @ % + = : , . / -.
//
// Non-ASCII runes (e.g. Unicode) are treated as unsafe, matching
// Python's re.ASCII behavior.
func hasOnlySafeChars(s string) bool {
	for _, r := range s {
		if !isSafeRune(r) {
			return false
		}
	}
	return true
}

// isSafeRune reports whether r is in the shlex-safe set.
func isSafeRune(r rune) bool {
	if r >= 'a' && r <= 'z' {
		return true
	}
	if r >= 'A' && r <= 'Z' {
		return true
	}
	if r >= '0' && r <= '9' {
		return true
	}
	switch r {
	case '_', '@', '%', '+', '=', ':', ',', '.', '/', '-':
		return true
	}
	return false
}

// QuotePrintable is Quote for a word printed on a terminal: the same word
// when arg holds no control (C0, DEL, C1) and no byte that is not UTF-8;
// else one ANSI-C quoted word, $'…' (read by bash, zsh and ksh), in which
// each such byte is written \xHH and \ and ' are escaped. Either way the
// word names the bytes of arg.
//
// SECURITY: a file name holding ESC [31m written into a command a person
// copies would drive their terminal; here it is printed as
// $'a\x1b[31m.log', which the shell turns back into the name.
//
// Go note: ranging over a string decodes UTF-8 rune by rune; a byte that
// is not UTF-8 comes back as utf8.RuneError with a width of 1, which
// tells it apart from a real U+FFFD (width 3).
func QuotePrintable(arg string) string {
	if isPrintableName(arg) {
		return Quote(arg)
	}
	var b strings.Builder
	b.WriteString("$'")
	for i := 0; i < len(arg); {
		r, width := utf8.DecodeRuneInString(arg[i:])
		switch {
		case r == utf8.RuneError && width == 1, isControl(r):
			// A C1 control is two bytes of UTF-8; each is written, so
			// every shell reads back the same bytes.
			for _, c := range []byte(arg[i : i+width]) {
				fmt.Fprintf(&b, `\x%02x`, c)
			}
		case r == '\\' || r == '\'':
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			b.WriteString(arg[i : i+width])
		}
		i += width
	}
	b.WriteByte('\'')
	return b.String()
}

// isPrintableName reports whether s holds no control and no byte that is
// not UTF-8.
func isPrintableName(s string) bool {
	for i := 0; i < len(s); {
		r, width := utf8.DecodeRuneInString(s[i:])
		if (r == utf8.RuneError && width == 1) || isControl(r) {
			return false
		}
		i += width
	}
	return true
}
