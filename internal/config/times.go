package config

// TimesEnv is the variable that makes `rx trace`, `rx logs trace` and
// `rx scan` read the log's timestamps for their answer. `--time` on those
// commands wins over it. `rx serve` does not read it: its findings always
// have times, and its matches when a request asks.
const TimesEnv = "RX_TIME"

// ReadTimes reports whether RX_TIME asks for times. It is off by
// default: a run then parses no timestamp for its answer. The variable
// takes the boolean forms of GetBoolEnv; any other value is refused as
// for RX_HIDDEN and RX_NO_INDEX, so times stay off.
func ReadTimes() bool {
	return GetBoolEnv(TimesEnv, false)
}
