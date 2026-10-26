package clicommand

import (
	"fmt"

	"github.com/spf13/pflag"
)

// appendingValue is a list flag's value whose every Set appends.
//
// pflag's stringArray value replaces the list on its own first Set and
// appends after it. Two spellings of one list flag (`-e` and `--regex`)
// are two flags whose values share one slice, each with its own "first
// Set", so the first use of the second spelling dropped what the first
// spelling gave. Wrapping both spellings' values with this type makes
// every use append, in the order given. The list starts empty (the
// flags are registered with a nil default), so nothing is lost by never
// replacing it.
//
// The embedded pflag.Value keeps Type and String, so `--help` and
// cobra's completion see the flag as before.
type appendingValue struct {
	pflag.Value
	list pflag.SliceValue
}

// Set appends val to the list, whichever spelling gave it.
func (v appendingValue) Set(val string) error {
	return v.list.Append(val)
}

// shareListFlag makes every spelling in names append to the one list
// their values share. Each name must be a registered flag whose value
// is a pflag.SliceValue (StringArrayVar gives one); anything else is a
// programming error and panics when the command is built.
func shareListFlag(flags *pflag.FlagSet, names ...string) {
	for _, name := range names {
		flag := flags.Lookup(name)
		if flag == nil {
			panic(fmt.Sprintf("shareListFlag: no flag --%s", name))
		}
		list, ok := flag.Value.(pflag.SliceValue)
		if !ok {
			panic(fmt.Sprintf("shareListFlag: --%s is not a list flag", name))
		}
		flag.Value = appendingValue{Value: flag.Value, list: list}
	}
}
