package signatures

// Times says whether a run wants the times of its findings: the choice
// a run makes once, and that its selection, its scans, its cache reads
// and its answers follow.
//
// Go note: the zero value is TimesWanted on purpose. A struct that
// holds a Times and does not set it asks for times.
type Times int

const (
	// TimesWanted gives every finding of the answer its time.
	TimesWanted Times = iota
	// TimesNotWanted gives no finding of the answer a time, and the word
	// default leaves out the signatures that need every line's time.
	TimesNotWanted
)

// RunsByDefault reports whether the default set of a run with this
// choice holds s, a signature of the catalogue's default set: every one
// with times; without them, every one but those that need every line's
// time (NeedsEveryLineTime), which such a run scans only when a word
// names them.
func (t Times) RunsByDefault(s *Signature) bool {
	return t == TimesWanted || !s.NeedsEveryLineTime()
}
