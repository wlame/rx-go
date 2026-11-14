package config

import (
	"regexp"
	"slices"
	"testing"
)

// settingNames is the name of every invalid_setting record in log, in
// the order they were written.
func settingNames(log string) []string {
	var names []string
	for _, m := range regexp.MustCompile(`invalid_setting name=(\S+)`).FindAllStringSubmatch(log, -1) {
		names = append(names, m[1])
	}
	return names
}

// CheckEverySetting writes the record of every bad integer and zone value
// at once, in the settings table's order whatever the order the reads
// come in later, and a later read of a checked value writes nothing
// more. The values are this test's own, so no other test of the package
// has had them warned already.
func TestCheckEverySetting_WarnsEachBadValueOnceInTheTablesOrder(t *testing.T) {
	log := captureWarnings(t)
	t.Setenv("RX_QUERY_TZ", "Venus/Port-every-setting")
	t.Setenv("RX_LOG_TZ", "Mars/Base-every-setting")
	t.Setenv("RX_TRACE_PENDING_MB", "every-setting")
	t.Setenv("RX_TRACE_CACHE_MAX_RECORDS", "every-setting")
	t.Setenv("RX_TREE_REFRESH_SECONDS", "every-setting")
	t.Setenv("RX_TRACE_CACHE_MIN_SCAN_MS", "every-setting")
	t.Setenv("RX_TIMESTAMP_LOOKBACK_KB", "every-setting")
	t.Setenv("RX_WORKERS", "every-setting")

	CheckEverySetting()

	want := []string{"RX_WORKERS", "RX_TIMESTAMP_LOOKBACK_KB", "RX_TREE_REFRESH_SECONDS", "RX_TRACE_CACHE_MIN_SCAN_MS", "RX_TRACE_CACHE_MAX_RECORDS", "RX_TRACE_PENDING_MB", "RX_LOG_TZ", "RX_QUERY_TZ"}
	if got := settingNames(log.String()); !slices.Equal(got, want) {
		t.Fatalf("records: got %q, want %q\n%s", got, want, log.String())
	}

	log.Reset()
	_ = LogTZ()
	_ = Workers()
	_ = TimestampLookbackBytes()
	if log.Len() != 0 {
		t.Errorf("a later read wrote more: %s", log.String())
	}
}

// Good values and unset ones write nothing.
func TestCheckEverySetting_WritesNothingForGoodValues(t *testing.T) {
	log := captureWarnings(t)
	t.Setenv("RX_WORKERS", "4")
	t.Setenv("RX_LOG_TZ", "UTC")

	CheckEverySetting()

	if log.Len() != 0 {
		t.Errorf("records for good values: %s", log.String())
	}
}
