package config

// CheckEverySetting reads every integer and zone setting once, in the
// order of the settings table (IntSettings, then ZoneSettings, as
// docs/configuration.md lists them), so the invalid_setting record of
// each bad value is written now. A later read of the same value, at
// start or by a request, writes nothing more: each variable and value
// is warned about once per process (warnedSettings).
//
// Only `rx serve` calls it, as it starts and before it binds: a server
// runs for hours, so a bad value is best named at once. Every other
// command reads, and checks, only the settings its answer needs, when
// it needs them, so a run started once per file does no work at start
// its answer does not use.
//
// A new integer or zone setting is checked here once it has its row in
// IntSettings or ZoneSettings. Booleans and strings carry no record of
// their own; RX_LOG_LEVEL is read by the logger.
func CheckEverySetting() {
	for _, setting := range IntSettings {
		_ = setting.Value()
	}
	for _, setting := range ZoneSettings {
		_ = setting.Value()
	}
}
