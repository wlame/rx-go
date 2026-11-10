package clicommand

import (
	"fmt"
	"io/fs"
	"testing"

	"github.com/wlame/rx-go/internal/logchain"
)

// A part that vanished at every attempt (an active file a rotation
// removed) is a changed chain, not a missing directory: the describe
// wraps the file's not-exist error in ErrPartChanged.
func TestLogChainFailure_AVanishedActiveFileIsExit7(t *testing.T) {
	vanished := fmt.Errorf("%w: %w", logchain.ErrPartChanged,
		&fs.PathError{Op: "open", Path: "/logs/app.log", Err: fs.ErrNotExist})

	got := logChainFailure("/logs/app.log", vanished)

	if got.Code != ExitChainChanged {
		t.Errorf("exit %d, want %d", got.Code, ExitChainChanged)
	}
	want := "the files of the chain kept changing while they were read: /logs/app.log"
	if got.Err.Error() != want {
		t.Errorf("message %q, want %q", got.Err.Error(), want)
	}
}

// A directory that does not exist stays exit 3.
func TestLogChainFailure_AMissingDirectoryIsExit3(t *testing.T) {
	missing := &fs.PathError{Op: "open", Path: "/nowhere", Err: fs.ErrNotExist}

	got := logChainFailure("/nowhere/app.log", missing)

	if got.Code != ExitFileNotFound {
		t.Errorf("exit %d, want %d", got.Code, ExitFileNotFound)
	}
	if want := "directory not found: /nowhere/app.log"; got.Err.Error() != want {
		t.Errorf("message %q, want %q", got.Err.Error(), want)
	}
}
