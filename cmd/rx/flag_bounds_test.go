package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A count of lines or matches below 0 has no meaning: rx trace refuses
// it with a usage error instead of reading it as 0 (the context flags)
// or as "no cap" (--max-results).
func TestExitCode_NegativeTraceCountIsTwo(t *testing.T) {
	_, path := writeLog(t)

	for flag, want := range map[string]string{
		"--context=-1":     "--context must be 0 or more, got -1",
		"--before=-1":      "--before must be 0 or more, got -1",
		"--after=-1":       "--after must be 0 or more, got -1",
		"--max-results=-5": "--max-results must be 0 or more, got -5",
	} {
		code, stdout, stderr := runRx(t, "trace", "line", path, flag, "--json")
		if code != 2 {
			t.Errorf("%s: exit %d, want 2 (stderr: %s)", flag, code, stderr)
		}
		if !strings.Contains(stderr, want) {
			t.Errorf("%s: stderr %q, want %q", flag, stderr, want)
		}
		if strings.TrimSpace(stdout) != "" {
			t.Errorf("%s: stdout should be empty, got %q", flag, stdout)
		}
	}
}

// 0 keeps its meanings: no context, and no cap on the matches; 1 caps.
func TestExitCode_ZeroTraceCountsAreAccepted(t *testing.T) {
	_, path := writeLog(t)

	matches := func(flags ...string) int {
		args := append([]string{"trace", "line", path, "--json"}, flags...)
		code, stdout, stderr := runRx(t, args...)
		if code != 0 {
			t.Fatalf("rx %v: exit %d (stderr: %s)", args, code, stderr)
		}
		var body struct {
			Matches []json.RawMessage `json:"matches"`
		}
		if err := json.Unmarshal([]byte(stdout), &body); err != nil {
			t.Fatalf("rx %v: %v in %q", args, err, stdout)
		}
		return len(body.Matches)
	}
	if got := matches("--context=0", "--max-results=0"); got != 2 {
		t.Errorf("--max-results=0 (unlimited): %d matches, want 2", got)
	}
	if got := matches("--max-results=1"); got != 1 {
		t.Errorf("--max-results=1: %d matches, want 1", got)
	}
}

// rx compress refuses a worker count below 1 and a frame size below one
// byte, each with a usage error, instead of clamping the workers to 1
// and letting the encoder replace the frame size with its default.
func TestExitCode_CompressBoundsAreTwo(t *testing.T) {
	dir, path := writeLog(t)

	// Each case names its own output, so a case that wrongly succeeds
	// cannot make the next one fail on an output that already exists.
	outputs := 0
	for flag, want := range map[string]string{
		"--workers=0":       "--workers must be 1 or more, got 0",
		"--workers=-3":      "--workers must be 1 or more, got -3",
		"--frame-size=0":    "--frame-size must be at least 1 byte",
		"--frame-size=-1":   "--frame-size must be at least 1 byte",
		"--frame-size=0B":   "--frame-size must be at least 1 byte",
		"--frame-size=0.1B": "--frame-size must be at least 1 byte",
		"--frame-size=2G":   "Error: --frame-size must be at most 128 MiB, got 2G",
		"--frame-size=1e3K": `Error: Frame-size "1e3K": strconv.ParseFloat: parsing "1E3": invalid syntax`,
	} {
		outputs++
		output := filepath.Join(dir, fmt.Sprintf("out%d.zst", outputs))
		code, _, stderr := runRx(t, "compress", path, flag, "--output="+output, "--no-index")
		if code != 2 {
			t.Errorf("%s: exit %d, want 2 (stderr: %s)", flag, code, stderr)
		}
		if !strings.Contains(stderr, want) {
			t.Errorf("%s: stderr %q, want %q", flag, stderr, want)
		}
	}
}

// A usage error leaves no --output-dir behind; with valid flags the
// directory is created and the output lands in it.
func TestExitCode_CompressUsageErrorCreatesNoOutputDir(t *testing.T) {
	dir, path := writeLog(t)
	newdir := filepath.Join(dir, "newdir")

	code, _, stderr := runRx(t, "compress", path, "--output-dir="+newdir, "--level=99", "--no-index")
	if code != 2 {
		t.Fatalf("--level=99: exit %d, want 2 (stderr: %s)", code, stderr)
	}
	if _, err := os.Stat(newdir); !os.IsNotExist(err) {
		t.Errorf("--output-dir exists after a usage error (stat: %v)", err)
	}

	code, _, stderr = runRx(t, "compress", path, "--output-dir="+newdir, "--level=3", "--no-index")
	if code != 0 {
		t.Fatalf("valid flags: exit %d (stderr: %s)", code, stderr)
	}
	if _, err := os.Stat(filepath.Join(newdir, "app.log.zst")); err != nil {
		t.Errorf("the output is not in --output-dir: %v", err)
	}
}

// A --threshold whose byte count does not fit in 64 bits is refused
// before anything is read, in every mode; it used to wrap, so a huge
// threshold indexed every file it meant to skip.
func TestExitCode_IndexThresholdWhoseBytesOverflowIsTwo(t *testing.T) {
	_, path := writeLog(t)
	for flag, want := range map[string]string{
		"--threshold=8796093022208":       "Error: --threshold must be at most 8796093022207, got 8796093022208",
		"--threshold=17592186044416":      "Error: --threshold must be at most 8796093022207, got 17592186044416",
		"--threshold=9223372036854775807": "Error: --threshold must be at most 8796093022207, got 9223372036854775807",
		"--threshold=-8796093022209":      "Error: --threshold must be at least -8796093022208, got -8796093022209",
	} {
		for _, mode := range [][]string{{"--json"}, {"--info", "--json"}, {"--delete"}} {
			args := append([]string{"index", path, flag}, mode...)
			code, stdout, stderr := runRx(t, args...)
			if code != 2 {
				t.Errorf("%v: exit %d, want 2 (stderr: %s)", args, code, stderr)
			}
			if !strings.Contains(stderr, want) {
				t.Errorf("%v: stderr %q, want %q", args, stderr, want)
			}
			if strings.TrimSpace(stdout) != "" {
				t.Errorf("%v: stdout %q, want nothing", args, stdout)
			}
		}
	}
}

// The largest threshold that fits skips the file; -1 indexes it.
func TestIndex_TakesTheLargestThresholdAndANegativeOne(t *testing.T) {
	_, path := writeLog(t)
	indexed := func(flag string) int {
		code, stdout, stderr := runRx(t, "index", path, flag, "--json")
		if code != 0 {
			t.Fatalf("%s: exit %d (stderr: %s)", flag, code, stderr)
		}
		var answer struct {
			Indexed []any `json:"indexed"`
		}
		if err := json.Unmarshal([]byte(stdout), &answer); err != nil {
			t.Fatalf("%s: %v in %q", flag, err, stdout)
		}
		return len(answer.Indexed)
	}
	if got := indexed("--threshold=8796093022207"); got != 0 {
		t.Errorf("--threshold=8796093022207: %d indexed, want 0", got)
	}
	if got := indexed("--threshold=-1"); got != 1 {
		t.Errorf("--threshold=-1: %d indexed, want 1", got)
	}
}
