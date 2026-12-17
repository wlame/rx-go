package main

// The examples of docs/concepts/rules.md run here as a reader runs them,
// on the files the page shows: every ```console fence, command by
// command, with the output and the exit codes the page gives; the JSON
// excerpt; and the tables that say what a condition answers on a file or
// whether it is refused. The page's own text is the fixture, so a changed
// log line changes the test too.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/wlame/rx-go/pkg/rxtypes"
)

// rulesPage is the page, from this package's directory.
var rulesPage = filepath.Join("..", "..", "docs", "concepts", "rules.md")

// rulesDocHost is the directory the page's commands run in, which the
// page calls /srv.
type rulesDocHost struct {
	t   *testing.T
	dir string
	env []string
}

// newRulesDocHost writes the files the page shows or describes: each log
// of a ```text fence under the last name before it, the gzip copy of the
// first one, the directory srv/, the log that passes the cap, and the
// signature files of the two ```yaml fences with their own names.
func newRulesDocHost(t *testing.T, fences []docFence) *rulesDocHost {
	t.Helper()
	h := &rulesDocHost{t: t, dir: t.TempDir()}
	body, err := os.ReadFile(rulesPage)
	if err != nil {
		t.Fatal(err)
	}
	page := strings.Split(string(body), "\n")
	logs := map[string]string{}
	var signatureFiles []string
	for _, fence := range fences {
		text := strings.Join(dedented(fence.lines), "\n") + "\n"
		switch fence.language {
		case "text":
			name := lastLogNamed(page[:fence.line-1])
			logs[name] = text
			h.write(name, []byte(text))
		case "yaml":
			signatureFiles = append(signatureFiles, text)
		}
	}
	if len(logs) != 7 || len(signatureFiles) != 2 {
		t.Fatalf("the page shows %d logs and %d signature files; the extractor is broken", len(logs), len(signatureFiles))
	}
	app := logs["logs/app.log"]
	h.write("logs/app.log.gz", gzipped(t, []byte(app)))
	h.write("srv/app.log", []byte(app))
	h.write("srv/db.log", []byte("2026-03-02 08:00:00 ERROR write /data/b.csv: no space left on device\n"+
		"2026-03-02 08:00:05 ERROR worker 2: cannot allocate memory\n"))
	h.write("srv/notes.txt", []byte("the export ran out of memory and left no space on the device\n"))
	refusal := "WARN upstream: connection refused\n"
	h.write("capped/pool.log", []byte(strings.Repeat(refusal, 150)+"ERROR pool exhausted\n"+refusal))
	h.write("yaml-demo/team.yml", []byte(signatureFiles[0]))
	h.write("signatures/team.yml", []byte(signatureFiles[1]))

	// The commands say `rx`; a link of that name leads to the test binary.
	bin := filepath.Join(h.dir, "bin")
	if err := os.Mkdir(bin, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(rxBinary(t), filepath.Join(bin, "rx")); err != nil {
		t.Fatal(err)
	}
	h.env = testEnviron("PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "RX_CACHE_DIR="+t.TempDir(),
		"RX_SIGNATURES_PATH="+filepath.Join(h.dir, "signatures"), "RX_TIME=", "RX_LOG_TZ=", "RX_MASK_SECRETS=")
	return h
}

// write writes a file of the host, in a directory made for it.
func (h *rulesDocHost) write(name string, body []byte) {
	h.t.Helper()
	path := filepath.Join(h.dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0o600); err != nil {
		h.t.Fatal(err)
	}
}

// shell runs one command line of the page in bash, which the page's
// unquoted braces need, and returns what a terminal shows and the exit
// code.
func (h *rulesDocHost) shell(line string) (string, int) {
	h.t.Helper()
	cmd := exec.Command("bash", "-c", line)
	cmd.Dir, cmd.Env = h.dir, h.env
	out, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		h.t.Fatalf("%s: %v", line, err)
	}
	text := string(out)
	if resolved, err := filepath.EvalSymlinks(h.dir); err == nil {
		text = strings.ReplaceAll(text, resolved, "/srv")
	}
	return strings.ReplaceAll(text, h.dir, "/srv"), cmd.ProcessState.ExitCode()
}

// dedented is the lines of a fence without the indentation of the list
// item it stands in, which its first line has.
func dedented(lines []string) []string {
	if len(lines) == 0 {
		return nil
	}
	indent := lines[0][:len(lines[0])-len(strings.TrimLeft(lines[0], " "))]
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = strings.TrimPrefix(line, indent)
	}
	return out
}

// logName is a log of the page named in its prose.
var logName = regexp.MustCompile("`(logs/[a-z]+\\.log)`")

// lastLogNamed is the last log lines name, which is the one a fence after
// them shows.
func lastLogNamed(lines []string) string {
	for i := len(lines) - 1; i >= 0; i-- {
		if names := logName.FindAllStringSubmatch(lines[i], -1); names != nil {
			return names[len(names)-1][1]
		}
	}
	return ""
}

// varying are the values of an output that differ from run to run.
var varying = []struct {
	pattern *regexp.Regexp
	with    string
}{
	{regexp.MustCompile(`(?m)^Request ID: .*$`), "Request ID: ID"},
	{regexp.MustCompile(`(?m)^Time: [0-9.]+s$`), "Time: SECONDS"},
	{regexp.MustCompile(`\bin [0-9]+\.[0-9]+s\b`), "in SECONDS"},
	// The size of a gzip copy depends on the compressor.
	{regexp.MustCompile(`\b[0-9]+(\.[0-9]+)? B\b`), "SIZE"},
}

// shownOutput is text as the page shows it: without the values that vary,
// and without the header lines when the page leaves them out.
func shownOutput(text string, withHeader bool) string {
	for _, v := range varying {
		text = v.pattern.ReplaceAllString(text, v.with)
	}
	if at := strings.Index(text, "\nRule "); at >= 0 && !withHeader {
		text = text[at:]
	}
	return strings.TrimRight(text, "\n")
}

func TestRulesDoc_ExamplesPrintWhatThePageShows(t *testing.T) {
	fences := docFences(t, rulesPage)
	h := newRulesDocHost(t, fences)
	commands, codes := 0, 0
	for _, fence := range fences {
		if fence.language != "console" {
			continue
		}
		lines, code := dedented(fence.lines), 0
		for i := 0; i < len(lines); i++ {
			command, isCommand := strings.CutPrefix(lines[i], "$ ")
			if !isCommand {
				t.Fatalf("rules.md:%d: output without a command: %q", fence.line+1+i, lines[i])
			}
			var shown []string
			for i+1 < len(lines) && !strings.HasPrefix(lines[i+1], "$ ") {
				i++
				shown = append(shown, lines[i])
			}
			want := strings.Join(shown, "\n")
			if command == "echo $?" {
				codes++
				if fmt.Sprint(code) != want {
					t.Errorf("rules.md:%d: the command before exits %d, the page says %s", fence.line+1+i, code, want)
				}
				continue
			}
			commands++
			var out string
			out, code = h.shell(command)
			withHeader := strings.HasPrefix(want, "Request ID:")
			if got := shownOutput(out, withHeader); got != shownOutput(want, withHeader) {
				t.Errorf("rules.md:%d: %s\nprints\n%s\nthe page shows\n%s", fence.line+1+i, command, got, want)
			}
		}
	}
	// An extractor that finds nothing would pass everything.
	if commands < 25 || codes < 4 {
		t.Fatalf("found %d commands and %d exit codes; the extractor is broken", commands, codes)
	}
}

// The JSON excerpt of the page is what --json gives in those members, and
// the block docs/cli/trace.md shows is what the rule of the page's
// signature file prints over the same directory.
func TestRulesDoc_JSONExcerptAndNamedRule(t *testing.T) {
	fences := docFences(t, rulesPage)
	h := newRulesDocHost(t, fences)
	out, code := h.shell(`rx --rule='[out-of-memory, ..1h, disk-full]' srv/ --json`)
	var got, shown rxtypes.TraceResponse
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != 1 {
		t.Fatalf("exit %d, %v\n%s", code, err, out)
	}
	excerpts := 0
	for _, fence := range fences {
		if fence.language != "json" {
			continue
		}
		excerpts++
		decoder := json.NewDecoder(bytes.NewBufferString(strings.Join(fence.lines, "\n")))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&shown); err != nil {
			t.Fatalf("rules.md:%d: %v", fence.line, err)
		}
	}
	if excerpts != 1 || !reflect.DeepEqual(got.Rules, shown.Rules) || !reflect.DeepEqual(got.RuleResults, shown.RuleResults) ||
		*got.CLICommand != *shown.CLICommand {
		t.Errorf("%d excerpts; --json gives\n%s", excerpts, out)
	}

	human, _ := h.shell("rx --rule=oom-then-disk srv")
	_, block, _ := strings.Cut(human, "\nRule ")
	tracePage, err := os.ReadFile(filepath.Join("..", "..", "docs", "cli", "trace.md"))
	if err != nil {
		t.Fatal(err)
	}
	if block == "" || !strings.Contains(string(tracePage), "```text\nRule "+block+"```\n") {
		t.Errorf("docs/cli/trace.md does not show the block\nRule %s", block)
	}
}

// Each table of conditions: what the page says a condition answers on the
// log shown above it, and which conditions it says are refused.
func TestRulesDoc_TablesOfConditions(t *testing.T) {
	h := newRulesDocHost(t, docFences(t, rulesPage))
	body, err := os.ReadFile(rulesPage)
	if err != nil {
		t.Fatal(err)
	}
	// The codes of the words the tables use, and the column they stand in.
	codes := map[string]int{"yes": 0, "no": 8, "refused": 2}
	accepted := map[int]bool{0: true, 1: true, 8: true}
	page := strings.Split(string(body), "\n")
	checked := 0
	column, log := 0, ""
	for i, line := range page {
		cells := strings.Split(strings.TrimSpace(line), "|")
		if len(cells) < 4 {
			column = 0
			continue
		}
		switch {
		case strings.TrimSpace(cells[1]) == "Condition" && strings.TrimSpace(cells[2]) == "Answer":
			column, log = 2, lastLogNamed(page[:i])
			continue
		case strings.TrimSpace(cells[1]) == "Condition" && strings.TrimSpace(cells[2]) == "With nothing found":
			column, log = 3, "logs/app.log"
			continue
		case column == 0 || strings.HasPrefix(cells[1], "---"):
			continue
		}
		condition := strings.Trim(strings.TrimSpace(cells[1]), "`")
		// The page's job-failed and job-retried are signatures of a team;
		// two built-ins stand for them where only acceptance counts.
		condition = strings.NewReplacer("job-failed", "error-line", "job-retried", "disk-full").Replace(condition)
		word := strings.TrimSpace(cells[column])
		out, code := h.shell("rx '--rule=" + condition + "' " + log)
		checked++
		if want, known := codes[word]; known && code != want || word == "accepted" && !accepted[code] {
			t.Errorf("rules.md:%d: %s on %s is %q on the page, the run exits %d\n%s", i+1, condition, log, word, code, out)
		}
		if _, known := codes[word]; !known && word != "accepted" {
			t.Errorf("rules.md:%d: unknown answer %q", i+1, word)
		}
	}
	if checked != 11 {
		t.Errorf("checked %d conditions, want the 11 of the page's tables", checked)
	}
}
