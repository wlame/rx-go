package webapi

import (
	"strings"

	"github.com/danielgtaylor/huma/v2"
)

// queryBooleanWords is the grammar of a boolean query parameter: the
// words of the RX_* switches (`true yes 1 on`, `false no 0 off`) widened
// by `t` and `f`, compared in ASCII lower case. Every spelling
// strconv.ParseBool reads (`T`, `TRUE`, `False`, ...) is in it with the
// meaning it had; any other word is left to huma, which answers it with
// 422 `invalid boolean (query.<name>)`. An empty value never reaches the
// table: huma reads it as absent, the default.
var queryBooleanWords = map[string]string{
	"true": "true", "yes": "true", "1": "true", "on": "true", "t": "true",
	"false": "false", "no": "false", "0": "false", "off": "false", "f": "false",
}

// queryBooleanGrammar is the sentence every boolean query parameter's
// description ends with (describeQueryBooleans).
const queryBooleanGrammar = "Reads `true`, `yes`, `on`, `1` or `t` and `false`, `no`, `off`, " +
	"`0` or `f`, in any letter case; an empty value is the default, `false`."

// readQueryBooleans is a huma middleware that lets huma read a boolean
// query parameter by queryBooleanWords. huma parses a boolean query
// value with strconv.ParseBool, which knows neither `yes` nor `on` nor a
// mixed case such as `tRuE`; this middleware runs before huma parses the
// parameters of the matched operation, finds each one declared in the
// query with a boolean schema, and when its value is a word of the
// grammar hands huma `true` or `false` in its place (queryOverrides).
// Values outside the grammar pass through unchanged, so huma's 422 and
// its words stay as they were.
//
// Go note: huma's middlewares are captured when an operation is
// registered, so the server installs this one before the first
// Register call.
func readQueryBooleans(ctx huma.Context, next func(huma.Context)) {
	var overrides map[string]string
	for _, param := range ctx.Operation().Parameters {
		if param.In != "query" || param.Schema == nil || param.Schema.Type != "boolean" {
			continue
		}
		raw := ctx.Query(param.Name)
		canonical, isWord := queryBooleanWords[asciiLower(raw)]
		if !isWord || canonical == raw {
			continue
		}
		if overrides == nil {
			overrides = map[string]string{}
		}
		overrides[param.Name] = canonical
	}
	if overrides == nil {
		next(ctx)
		return
	}
	next(queryOverrides{wrappedContext: ctx, values: overrides})
}

// wrappedContext is huma.Context under another name. Go note: an
// embedded field is named after its type, and a field named Context
// would hide huma.Context's own Context() method; embedding through
// this alias names the field wrappedContext instead.
type wrappedContext = huma.Context

// queryOverrides is a huma.Context whose Query answers the named
// parameters with the given values; every other call goes to the
// wrapped context (Go note: embedding an interface forwards its
// methods, and the one defined here takes precedence).
type queryOverrides struct {
	wrappedContext
	values map[string]string
}

// Query returns the override of name, or the request's own value.
func (c queryOverrides) Query(name string) string {
	if value, ok := c.values[name]; ok {
		return value
	}
	return c.wrappedContext.Query(name)
}

// asciiLower lower-cases the ASCII letters of s and leaves every other
// byte alone, so a non-ASCII letter never turns into a word of the
// grammar (Unicode case mapping would take the Kelvin sign to `k`).
func asciiLower(s string) string {
	return strings.Map(func(r rune) rune {
		if 'A' <= r && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, s)
}

// describeQueryBooleans ends the description of every boolean query
// parameter of the document, and of its schema, with the grammar
// readQueryBooleans reads (queryBooleanGrammar), after a full stop when
// the description has none. It runs once, after every operation is
// registered.
func describeQueryBooleans(doc *huma.OpenAPI) {
	for _, item := range doc.Paths {
		for _, op := range []*huma.Operation{item.Get, item.Put, item.Post, item.Delete, item.Options, item.Head, item.Patch, item.Trace} {
			if op == nil {
				continue
			}
			for _, param := range op.Parameters {
				if param.In != "query" || param.Schema == nil || param.Schema.Type != "boolean" {
					continue
				}
				param.Description = withSentence(param.Description, queryBooleanGrammar)
				param.Schema.Description = param.Description
			}
		}
	}
}

// withSentence appends sentence to text, after a full stop when text
// does not end with one.
func withSentence(text, sentence string) string {
	if text == "" {
		return sentence
	}
	if !strings.HasSuffix(text, ".") {
		text += "."
	}
	return text + " " + sentence
}
