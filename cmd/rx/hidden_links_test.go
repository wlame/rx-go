package main

// A directory walk without search roots holds every symbolic link it
// meets to the hidden rule: a link whose target passes through a dot
// entry is skipped with the hidden reason unless --hidden is given, the
// same answer a walk under a search root gives. A link named on the
// command line is the caller's choice and is followed.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

const hiddenLinkReason = "symlink leads into a hidden entry; " +
	"pass --hidden (or set RX_HIDDEN=true) to include hidden files and directories"

// hiddenLinksTree builds logs/ with a plain log, a hidden log and a link
// to it, and a link to a log inside a hidden directory beside logs/.
func hiddenLinksTree(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, sub := range []string{"logs", ".private"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		"logs/a.log":       "LINE 1 ERROR a\n",
		"logs/.hidden.log": "LINE 1 ERROR h\n",
		".private/p.log":   "LINE 1 ERROR p\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	links := map[string]string{"logs/hid.log": ".hidden.log", "logs/priv.log": "../.private/p.log"}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// hiddenLinksAnswer holds the fields of a trace answer these tests read.
type hiddenLinksAnswer struct {
	Files        map[string]string `json:"files"`
	ScannedFiles []string          `json:"scanned_files"`
	SkippedFiles []string          `json:"skipped_files"`
	SkipReasons  []struct {
		Path   string `json:"path"`
		Reason string `json:"reason"`
	} `json:"skip_reasons"`
	Matches []struct {
		LineText string `json:"line_text"`
	} `json:"matches"`
}

func traceHiddenLinks(t *testing.T, dir string, args ...string) hiddenLinksAnswer {
	t.Helper()
	argv := append([]string{"trace", "-e", "ERROR"}, args...)
	code, stdout, stderr := runRxIn(t, dir, nil, append(argv, "--json")...)
	if code != 0 {
		t.Fatalf("rx %v exited %d: %s", argv, code, stderr)
	}
	var answer hiddenLinksAnswer
	if err := json.Unmarshal([]byte(stdout), &answer); err != nil {
		t.Fatalf("decode %q: %v", stdout, err)
	}
	return answer
}

func TestTraceWalk_SkipsALinkIntoAHiddenEntryWithTheHiddenReason(t *testing.T) {
	answer := traceHiddenLinks(t, hiddenLinksTree(t), "logs")

	if want := []string{"logs/a.log"}; !reflect.DeepEqual(answer.ScannedFiles, want) {
		t.Errorf("scanned_files = %v, want %v", answer.ScannedFiles, want)
	}
	if want := []string{"logs/hid.log", "logs/priv.log"}; !reflect.DeepEqual(answer.SkippedFiles, want) {
		t.Errorf("skipped_files = %v, want %v", answer.SkippedFiles, want)
	}
	for _, skip := range answer.SkipReasons {
		if skip.Reason != hiddenLinkReason {
			t.Errorf("skip reason of %s = %q, want %q", skip.Path, skip.Reason, hiddenLinkReason)
		}
	}
}

func TestTraceWalk_WithHiddenFollowsTheLinks(t *testing.T) {
	answer := traceHiddenLinks(t, hiddenLinksTree(t), "logs", "--hidden")

	// hid.log is .hidden.log under a second name: searched once.
	want := []string{"logs/.hidden.log", "logs/a.log", "logs/priv.log"}
	if !reflect.DeepEqual(answer.ScannedFiles, want) {
		t.Errorf("scanned_files = %v, want %v", answer.ScannedFiles, want)
	}
	if len(answer.SkippedFiles) != 0 {
		t.Errorf("skipped_files = %v, want none", answer.SkippedFiles)
	}
}

func TestTrace_ALinkIntoAHiddenEntryNamedOnTheCommandLineIsFollowed(t *testing.T) {
	answer := traceHiddenLinks(t, hiddenLinksTree(t), "logs/hid.log")

	if want := map[string]string{"f1": "logs/hid.log"}; !reflect.DeepEqual(answer.Files, want) {
		t.Errorf("files = %v, want %v", answer.Files, want)
	}
	if len(answer.Matches) != 1 || answer.Matches[0].LineText != "LINE 1 ERROR h" {
		t.Errorf("matches = %+v, want the hidden file's line", answer.Matches)
	}
}
