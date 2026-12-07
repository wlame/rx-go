package clicommand

import (
	"github.com/spf13/cobra"

	"github.com/wlame/rx-go/internal/config"
	"github.com/wlame/rx-go/internal/signatures"
	"github.com/wlame/rx-go/internal/trace"
)

// timeFlag is the flag of `rx trace`, `rx logs trace` and `rx scan` that
// makes a run read the log's timestamps for its answer. Without it, and without RX_TIME,
// a run parses no timestamp for its matches or its findings.
const timeFlag = "time"

// What --time does on each command that has it, for its help.
const (
	traceTimeUsage = "Read the log's timestamps for the answer: every match and every finding gets its time_ms, and the " +
		"default set keeps the signatures that need every line's time (default: RX_TIME, else off)"
	logsTraceTimeUsage = "Read the log's timestamps for the answer: every match gets the time of its line, across the " +
		"parts of a chain (default: RX_TIME, else off)"
	scanTimeUsage = "Store every finding with its time, and scan the signatures of the default set that need " +
		"every line's time (default: RX_TIME, else off)"
)

// bindTimeFlag declares --time on cmd with the command's own usage text.
// Its default is a plain false, whatever RX_TIME holds: timesWanted
// reads the variable when the flag is not given, and the table of
// equivalent commands (webapi.CLICommandOperations) takes "false" as the
// value rx uses without the flag.
func bindTimeFlag(cmd *cobra.Command, usage string) {
	cmd.Flags().Bool(timeFlag, false, usage)
}

// timesWanted reports whether a run of cmd reads times: --time when the
// command line gives it (so --time=false turns them off even with
// RX_TIME=1), otherwise RX_TIME (config.ReadTimes). cmd must have the
// flag (bindTimeFlag).
func timesWanted(cmd *cobra.Command) bool {
	return flagOrSetting(cmd, timeFlag, config.ReadTimes)
}

// findingTimes is a run's choice of times as the catalogue's selection
// and the findings cache take it.
func findingTimes(readTimes bool) signatures.Times {
	if readTimes {
		return signatures.TimesWanted
	}
	return signatures.TimesNotWanted
}

// matchTimes is a run's choice of times as a search takes it: how the
// time of each match is read (the look-back RX_TIMESTAMP_LOOKBACK_KB and
// the log zone RX_LOG_TZ, which the findings' times are read with too),
// or nil for a run without times.
func matchTimes(readTimes bool) *trace.MatchTimes {
	if !readTimes {
		return nil
	}
	return &trace.MatchTimes{Lookback: config.TimestampLookbackBytes(), LogZone: config.LogTZ().Location}
}

// flagOrSetting is the value of the boolean flag name of cmd when the
// command line gives it, true or false, and setting() otherwise. cmd
// must have declared the flag.
func flagOrSetting(cmd *cobra.Command, name string, setting func() bool) bool {
	// Go note: Changed tells a flag the user wrote from one left at its
	// default, which the value alone cannot: an absent flag and
	// --flag=false both read false.
	if !cmd.Flags().Changed(name) {
		return setting()
	}
	// GetBool fails only for a flag that is not a registered bool; the
	// caller registered it, so the error is nil here.
	on, _ := cmd.Flags().GetBool(name)
	return on
}
