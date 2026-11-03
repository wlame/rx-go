package main

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// `rx PATTERN` with no path reads standard input when it is not a
// terminal. When nothing has arrived after a second, a hint on stderr
// says so; the read goes on, and what arrives when the pipe closes is
// searched. `-`, which asks for standard input on purpose, gets no hint,
// nor does input that arrives at once.

const stdinHint = "Hint: no PATH given, so rx is reading the text to search from standard input; " +
	"pass a PATH to search files, or '-' to read standard input on purpose"

// startWithSilentStdin starts rx with args and a standard input pipe the
// test holds open and writes nothing to. It returns the process, the
// pipe's writing end and a reader of its stderr.
func startWithSilentStdin(t *testing.T, args ...string) (*exec.Cmd, io.WriteCloser, *bufio.Reader, io.Reader) {
	t.Helper()
	cmd := rxCommand(t, []string{"RX_CACHE_DIR=" + t.TempDir()}, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return cmd, stdin, bufio.NewReader(stderr), stdout
}

func TestStdinHint_ASilentPipeWithoutAPathGetsTheHintAndIsStillSearched(t *testing.T) {
	cmd, stdin, stderr, stdout := startWithSilentStdin(t, "ERROR", "--json")

	// The wait is for the line itself: the hint comes once a second has
	// passed with no byte, however long the process took to start.
	first, err := stderr.ReadString('\n')
	if err != nil || strings.TrimSuffix(first, "\n") != stdinHint {
		t.Fatalf("first stderr line: %q, %v", first, err)
	}
	if _, err := io.WriteString(stdin, "a ERROR b\n"); err != nil {
		t.Fatal(err)
	}
	_ = stdin.Close()
	out, _ := io.ReadAll(stdout)
	rest, _ := io.ReadAll(stderr)
	if code := exitCodeOf(t, cmd.Wait()); code != 0 {
		t.Fatalf("exit %d; stderr: %s", code, rest)
	}
	var answer struct {
		Matches []struct {
			LineText string `json:"line_text"`
		} `json:"matches"`
	}
	if err := json.Unmarshal(out, &answer); err != nil {
		t.Fatalf("decode: %v\n%s", err, out)
	}
	if len(answer.Matches) != 1 || answer.Matches[0].LineText != "a ERROR b" {
		t.Errorf("matches: %+v", answer.Matches)
	}
	if len(rest) != 0 {
		t.Errorf("more on stderr after the one hint: %q", rest)
	}
}

// The input is in the pipe, and the pipe closed, before rx starts: its
// first read returns bytes at once.
func TestStdinHint_InputThatArrivesAtOnceGetsNoHint(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, "a ERROR b\n"); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	cmd := rxCommand(t, []string{"RX_CACHE_DIR=" + t.TempDir()}, "ERROR", "--json")
	cmd.Stdin = r
	var stderr strings.Builder
	cmd.Stderr = &stderr
	err = cmd.Run()
	_ = r.Close()
	if code := exitCodeOf(t, err); code != 0 {
		t.Fatalf("exit %d; stderr: %s", code, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr: %q", stderr.String())
	}
}

// `-` never gets the hint. Its process starts first, so by the time the
// process without a path prints its hint, the one with `-` has waited at
// least as long; it has printed nothing.
func TestStdinHint_ADashGetsNoHintWhileAReadWithoutAPathGetsIt(t *testing.T) {
	dash, dashStdin, dashStderr, _ := startWithSilentStdin(t, "ERROR", "-", "--json")
	_, _, bareStderr, _ := startWithSilentStdin(t, "ERROR", "--json")

	first, err := bareStderr.ReadString('\n')
	if err != nil || strings.TrimSuffix(first, "\n") != stdinHint {
		t.Fatalf("the read without a path: first stderr line %q, %v", first, err)
	}
	_ = dashStdin.Close()
	rest, _ := io.ReadAll(dashStderr)
	if code := exitCodeOf(t, dash.Wait()); code != 0 {
		t.Errorf("rx ERROR - exit %d; stderr: %s", code, rest)
	}
	if len(rest) != 0 {
		t.Errorf("rx ERROR - wrote on stderr: %q", rest)
	}
}
