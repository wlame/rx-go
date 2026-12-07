package webapi

// The golden OpenAPI document is the contract rx-viewer generates its
// types from. openapi_test.go checks that the router describes itself
// as the document says; the tests here check that the router *answers*
// as the document says. They start the real router over small fixtures
// (plain, gzip, seekable zstd, empty, 3- and 7-line files), call every
// operation for its success and its main error statuses, and validate
// each body against the schema the document declares for that status
// and content type. A status the operation does not declare fails the
// test, and so does an operation no call reached.
//
// The validator is a full JSON Schema 2020-12 implementation, not
// huma's own: huma's matches property names without regard to case and
// accepts null for any optional property, which would let through the
// kind of mismatch these tests exist to catch.

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/wlame/rx-go/internal/paths"
	"github.com/wlame/rx-go/internal/signatures"
	"github.com/wlame/rx-go/internal/sigscan"
	"github.com/wlame/rx-go/internal/tasks"
	"github.com/wlame/rx-go/internal/testutil/journalfixture"
)

// goldenResourceURL is the name the golden document is registered under
// in the schema compiler; schema locations are fragments of it.
const goldenResourceURL = "file:///openapi.golden.json"

// unknownTaskID is a well-formed task id no task has.
const unknownTaskID = "00000000-0000-0000-0000-000000000000"

// contract is the golden document, ready to hand out the compiled
// schema of any response it declares.
type contract struct {
	doc      map[string]any
	compiler *jsonschema.Compiler
}

func loadContract(t *testing.T) *contract {
	t.Helper()
	f, err := os.Open(goldenPath)
	if err != nil {
		t.Fatalf("open golden spec: %v", err)
	}
	defer func() { _ = f.Close() }()
	doc, err := jsonschema.UnmarshalJSON(f)
	if err != nil {
		t.Fatalf("parse golden spec: %v", err)
	}
	compiler := jsonschema.NewCompiler()
	// OpenAPI 3.1 schemas are JSON Schema 2020-12. Formats such as
	// date-time are checked, not only annotated.
	compiler.DefaultDraft(jsonschema.Draft2020)
	compiler.AssertFormat()
	if err := compiler.AddResource(goldenResourceURL, doc); err != nil {
		t.Fatalf("register golden spec: %v", err)
	}
	return &contract{doc: doc.(map[string]any), compiler: compiler}
}

// operations lists every "METHOD /template" the document declares.
func (c *contract) operations() []string {
	var ops []string
	for template, item := range c.doc["paths"].(map[string]any) {
		for method := range item.(map[string]any) {
			ops = append(ops, strings.ToUpper(method)+" "+template)
		}
	}
	sort.Strings(ops)
	return ops
}

// response returns the response object the operation declares for
// status, or nil when it declares none. The "default" response does not
// count: a status the operation can answer must be listed by number.
func (c *contract) response(method, template string, status int) map[string]any {
	item, _ := c.doc["paths"].(map[string]any)[template].(map[string]any)
	op, _ := item[strings.ToLower(method)].(map[string]any)
	responses, _ := op["responses"].(map[string]any)
	declared, _ := responses[strconv.Itoa(status)].(map[string]any)
	return declared
}

// schemaFor compiles the schema declared for one status and media type
// of one operation.
func (c *contract) schemaFor(method, template string, status int, mediaType string) (*jsonschema.Schema, error) {
	location := goldenResourceURL + "#" + jsonPointer(
		"paths", template, strings.ToLower(method), "responses", strconv.Itoa(status), "content", mediaType, "schema")
	return c.compiler.Compile(location)
}

// jsonPointer joins tokens into a JSON pointer (RFC 6901), escaped for
// use as a URL fragment.
func jsonPointer(tokens ...string) string {
	var b strings.Builder
	for _, token := range tokens {
		token = strings.ReplaceAll(token, "~", "~0")
		token = strings.ReplaceAll(token, "/", "~1")
		b.WriteString("/" + url.PathEscape(token))
	}
	return b.String()
}

// apiCall is one request and the status it should get.
type apiCall struct {
	label    string
	method   string
	template string      // the operation's path as the document lists it
	path     string      // the concrete path requested
	query    url.Values  // nil for none
	body     any         // nil for none; a string is sent as it is
	header   http.Header // extra request headers; nil for none
	want     int         // 0 accepts any status the operation declares
}

// conformanceRun sends calls to one server and checks each answer
// against the contract.
type conformanceRun struct {
	t        *testing.T
	base     string
	contract *contract
	answered map[string][]int // "METHOD /template" → statuses seen
}

// check sends call, checks its status and body against the contract in
// a subtest named after the call, and returns the decoded body (nil
// when it is not a JSON object).
func (r *conformanceRun) check(call apiCall) map[string]any {
	r.t.Helper()
	status, mediaType, raw := r.send(call)
	op := call.method + " " + call.template
	r.answered[op] = append(r.answered[op], status)

	var decoded map[string]any
	_ = json.Unmarshal(raw, &decoded)
	r.t.Run(call.label, func(t *testing.T) {
		if call.want != 0 && status != call.want {
			t.Errorf("status %d, want %d; body %s", status, call.want, bodyExcerpt(raw))
		}
		if problem := r.contract.mismatch(call.method, call.template, status, mediaType, raw); problem != "" {
			t.Error(problem)
		}
	})
	return decoded
}

// mismatch reports how an answer departs from the contract, or "" when
// it conforms: a status the operation does not declare, a media type
// the status does not declare, a body that is not JSON, or a body the
// declared schema rejects.
func (c *contract) mismatch(method, template string, status int, mediaType string, raw []byte) string {
	op := method + " " + template
	declared := c.response(method, template, status)
	if declared == nil {
		return fmt.Sprintf("%s answered %d, which the operation does not declare; body %s", op, status, bodyExcerpt(raw))
	}
	content, _ := declared["content"].(map[string]any)
	if _, ok := content[mediaType]; !ok {
		return fmt.Sprintf("%s %d answered %q, the document declares %v", op, status, mediaType, keys(content))
	}
	schema, err := c.schemaFor(method, template, status, mediaType)
	if err != nil {
		return fmt.Sprintf("compile the schema of %s %d: %v", op, status, err)
	}
	instance, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return fmt.Sprintf("%s %d: body is not JSON: %v; body %s", op, status, err, bodyExcerpt(raw))
	}
	if err := schema.Validate(instance); err != nil {
		return fmt.Sprintf("body does not match the schema of %s %d:\n%v\nbody %s", op, status, err, bodyExcerpt(raw))
	}
	return ""
}

// send performs the request and returns the status, the media type of
// the answer and its body.
func (r *conformanceRun) send(call apiCall) (int, string, []byte) {
	r.t.Helper()
	target := r.base + call.path
	if call.query != nil {
		target += "?" + call.query.Encode()
	}
	var body io.Reader
	switch b := call.body.(type) {
	case nil:
	case string:
		body = strings.NewReader(b)
	default:
		encoded, err := json.Marshal(b)
		if err != nil {
			r.t.Fatalf("%s: encode body: %v", call.label, err)
		}
		body = bytes.NewReader(encoded)
	}
	req, err := http.NewRequest(call.method, target, body)
	if err != nil {
		r.t.Fatalf("%s: new request: %v", call.label, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for name, values := range call.header {
		req.Header[name] = values
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatalf("%s: %v", call.label, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		r.t.Fatalf("%s: read body: %v", call.label, err)
	}
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	return resp.StatusCode, mediaType, raw
}

// finishTask waits for a task to leave queued and running, then checks
// its answer as a call of GET /v1/tasks/{task_id}.
func (r *conformanceRun) finishTask(label string, created map[string]any) map[string]any {
	r.t.Helper()
	taskID, _ := created["task_id"].(string)
	if taskID == "" {
		r.t.Fatalf("%s: no task_id in %v", label, created)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		_, _, raw := r.send(apiCall{label: label, method: http.MethodGet, path: "/v1/tasks/" + taskID})
		var task struct {
			Status string `json:"status"`
		}
		_ = json.Unmarshal(raw, &task)
		if task.Status == "completed" || task.Status == "failed" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	return r.check(apiCall{label: label, method: http.MethodGet, template: "/v1/tasks/{task_id}",
		path: "/v1/tasks/" + taskID, want: http.StatusOK})
}

// requireEveryOperationSucceeded fails the test for each operation of
// the document that no call reached with a 2xx answer.
func (r *conformanceRun) requireEveryOperationSucceeded() {
	r.t.Helper()
	for _, op := range r.contract.operations() {
		succeeded := false
		for _, status := range r.answered[op] {
			succeeded = succeeded || (status >= 200 && status < 300)
		}
		if !succeeded {
			r.t.Errorf("%s: no call got a success answer (statuses seen: %v)", op, r.answered[op])
		}
	}
}

// conformanceFixtures writes the files the calls use under a fresh
// search root and returns the root.
func conformanceFixtures(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write := func(name string, body []byte) {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(path, body, 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	var log bytes.Buffer
	for n := 1; n <= 3000; n++ {
		level := [...]string{"INFO", "INFO", "WARN", "INFO", "ERROR"}[n%5]
		fmt.Fprintf(&log, "LINE %d %s request served in %d ms\n", n, level, n%311)
		if n%700 == 0 {
			fmt.Fprintf(&log, "Traceback (most recent call last):\n  File \"app.py\", line %d, in handle\nValueError: bad input\n", n)
		}
	}
	write("app.log", log.Bytes())
	write("app.log.gz", gzipped(t, log.Bytes()))
	// Truncated gzip: a compress task over it fails.
	broken := gzipped(t, log.Bytes())
	write("broken.log.gz", broken[:len(broken)/2])
	write("three.log", []byte("LINE 1 alpha\nLINE 2 beta\nLINE 3 gamma\n"))
	write("seven.log", []byte("LINE 1\nLINE 2\nLINE 3\nLINE 4\nLINE 5\nLINE 6\nLINE 7\n"))
	write("empty.log", nil)
	write("sub/other.log", []byte("LINE 1 nested ERROR\n"))
	// Timestamped lines, so an index answer carries a time_summary
	// object rather than null.
	var timed bytes.Buffer
	for n := 1; n <= 300; n++ {
		fmt.Fprintf(&timed, "2031-12-17 07:%02d:%02d.%03d INFO request %d served\n", n/60, n%60, n%1000, n)
	}
	write("timed.log", timed.Bytes())
	// Its gzip copy, never indexed: a time range of it is unknown.
	write("timed.log.gz", gzipped(t, timed.Bytes()))
	// Two lines before the first timestamp, then records each followed
	// by a traceback line: line_timestamps holds nulls and inherited
	// values.
	var traced bytes.Buffer
	traced.WriteString("starting\nconfig loaded\n")
	for n := 1; n <= 10; n++ {
		fmt.Fprintf(&traced, "2031-12-17 07:00:%02d.000 ERROR request %d failed\n\tat handler(app.py:%d)\n", n, n, n)
	}
	write("traced.log", traced.Bytes())
	// Timestamped lines on two dates: a time of day alone names a moment
	// on each, so a query for one is refused.
	write("midnight.log", []byte("2031-12-17 23:59:59.000 LINE 1\n2031-12-18 00:00:01.000 LINE 2\n"+
		"2031-12-18 00:00:02.000 LINE 3\n"))
	if err := os.MkdirAll(filepath.Join(root, "emptydir"), 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	// A rotated log with a missing number: a log chain.
	write("rotated/app.log", []byte("2031-12-17 07:00:03.000 LINE 3\n"))
	write("rotated/app.log.1", []byte("2031-12-17 07:00:02.000 LINE 2\n"))
	write("rotated/app.log.3.gz", gzipped(t, []byte("2031-12-17 07:00:01.000 LINE 1\n")))
	// A chain whose frozen part has no timestamps: an invalid chain.
	write("broken/x.log", []byte("2031-12-17 07:00:03.000 LINE 2\n"))
	write("broken/x.log.1", []byte("no time here\n"))
	// A damaged systemd journal, whose index has a journal section with
	// a first damaged entry, and one whose header rx cannot read, which
	// the tree lists with its not_text_reason.
	if err := os.MkdirAll(filepath.Join(root, "journal"), 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeDamagedJournal(t, filepath.Join(root, "journal"), "system.journal")
	unreadable := copyJournal(t, "basic-none-regular", filepath.Join(root, "journal"), "flags.journal")
	journalfixture.AddUnknownIncompatibleFlag(t, unreadable)
	return root
}

func gzipped(t *testing.T, text []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	_, _ = w.Write(text)
	if err := w.Close(); err != nil {
		t.Fatalf("gzip: %v", err)
	}
	return buf.Bytes()
}

func TestOpenAPIConformance_EveryAnswerMatchesTheGoldenDocument(t *testing.T) {
	t.Setenv("RX_CACHE_DIR", t.TempDir())
	rgPath, err := exec.LookPath("rg")
	if err != nil {
		t.Fatalf("ripgrep is required: %v", err)
	}
	root := conformanceFixtures(t)
	if err := paths.SetSearchRoots([]string{root}); err != nil {
		t.Fatalf("set roots: %v", err)
	}
	t.Cleanup(paths.Reset)
	manager := tasks.New(tasks.Config{})
	// The built-in signatures, every example checked, as `rx serve`
	// loads them, without the user's files.
	catalogue := signatures.Load(signatures.LoadOptions{Paths: []string{}, CheckExamples: sigscan.CheckExamples})
	ts := httptest.NewServer(NewServer(Config{AppVersion: "conformance-test", RipgrepPath: rgPath, TaskManager: manager,
		Signatures: catalogue}))
	t.Cleanup(ts.Close)
	t.Cleanup(func() { awaitEveryTask(t, manager) })

	run := &conformanceRun{t: t, base: ts.URL, contract: loadContract(t), answered: map[string][]int{}}
	at := func(name string) string { return filepath.Join(root, name) }
	q := func(pairs ...string) url.Values {
		v := url.Values{}
		for i := 0; i+1 < len(pairs); i += 2 {
			v.Add(pairs[i], pairs[i+1])
		}
		return v
	}
	get := func(label, template string, query url.Values, want int) map[string]any {
		return run.check(apiCall{label: label, method: http.MethodGet, template: template, path: template, query: query, want: want})
	}
	post := func(label, template string, body any, want int) map[string]any {
		return run.check(apiCall{label: label, method: http.MethodPost, template: template, path: template, body: body, want: want})
	}

	get("health", "/health", nil, http.StatusOK)

	get("tree of the roots", "/v1/tree", nil, http.StatusOK)
	get("tree of a directory", "/v1/tree", q("path", root), http.StatusOK)
	get("tree of a file", "/v1/tree", q("path", at("app.log")), http.StatusBadRequest)
	get("tree outside the root", "/v1/tree", q("path", "/etc"), http.StatusForbidden)
	get("tree of a missing path", "/v1/tree", q("path", at("nope")), http.StatusNotFound)

	get("log chains of a directory", "/v1/logs/chains", q("path", at("rotated")), http.StatusOK)
	get("log chains of a directory without any", "/v1/logs/chains", q("path", at("emptydir")), http.StatusOK)
	get("log chains of a file", "/v1/logs/chains", q("path", at("app.log")), http.StatusBadRequest)
	get("log chains outside the root", "/v1/logs/chains", q("path", "/etc"), http.StatusForbidden)
	get("log chains of a missing path", "/v1/logs/chains", q("path", at("nope")), http.StatusNotFound)
	get("log chains without a path", "/v1/logs/chains", nil, http.StatusUnprocessableEntity)

	get("log chain", "/v1/logs/chain", q("path", at("rotated/app.log")), http.StatusOK)
	get("log chain with an old fingerprint", "/v1/logs/chain",
		q("path", at("rotated/app.log"), "fingerprint", "0000000000000000"), http.StatusConflict)
	get("log chain of a lone file", "/v1/logs/chain", q("path", at("app.log")), http.StatusNotFound)
	get("log chain without a name", "/v1/logs/chain", q("path", root+"/"), http.StatusBadRequest)
	get("log chain outside the root", "/v1/logs/chain", q("path", "/etc/syslog"), http.StatusForbidden)
	get("log chain without a path", "/v1/logs/chain", nil, http.StatusUnprocessableEntity)

	postQuery := func(label, template string, query url.Values, want int) map[string]any {
		return run.check(apiCall{label: label, method: http.MethodPost, template: template, path: template, query: query, want: want})
	}
	chainTask := postQuery("index a log chain", "/v1/logs/index", q("path", at("rotated/app.log"), "force", "true"), http.StatusOK)
	run.finishTask("finished log chain index task", chainTask)
	postQuery("index a log chain with an old fingerprint", "/v1/logs/index",
		q("path", at("rotated/app.log"), "fingerprint", "0000000000000000"), http.StatusConflict)
	postQuery("index a lone file as a chain", "/v1/logs/index", q("path", at("app.log")), http.StatusNotFound)
	postQuery("index a chain without a name", "/v1/logs/index", q("path", root+"/"), http.StatusBadRequest)
	postQuery("index a chain outside the root", "/v1/logs/index", q("path", "/etc/syslog"), http.StatusForbidden)
	postQuery("index a chain without a path", "/v1/logs/index", nil, http.StatusUnprocessableEntity)
	get("log chain after its index task", "/v1/logs/chain", q("path", at("rotated/app.log")), http.StatusOK)

	get("log samples by line", "/v1/logs/samples", q("path", at("rotated/app.log"), "lines", "1-3,2,99", "context", "1"), http.StatusOK)
	get("log samples by time", "/v1/logs/samples",
		q("path", at("rotated/app.log"), "timestamps", "2031-12-17 07:00:02", "timestamps", "2031-12-17 07:00:01..2031-12-17 07:00:02"),
		http.StatusOK)
	get("log samples of a part", "/v1/logs/samples", q("path", at("rotated/app.log"), "part", "app.log.1", "lines", "1"), http.StatusOK)
	get("log samples with an old fingerprint", "/v1/logs/samples",
		q("path", at("rotated/app.log"), "lines", "1", "fingerprint", "0000000000000000"), http.StatusConflict)
	get("log samples of an invalid chain", "/v1/logs/samples", q("path", at("broken/x.log"), "lines", "1"), http.StatusUnprocessableEntity)
	get("log samples of a lone file", "/v1/logs/samples", q("path", at("app.log"), "lines", "1"), http.StatusNotFound)
	get("log samples outside the root", "/v1/logs/samples", q("path", "/etc/syslog", "lines", "1"), http.StatusForbidden)
	get("log samples without lines or times", "/v1/logs/samples", q("path", at("rotated/app.log")), http.StatusBadRequest)
	get("log samples without a path", "/v1/logs/samples", q("lines", "1"), http.StatusUnprocessableEntity)

	get("log trace of a directory", "/v1/logs/trace", q("path", at("rotated"), "regexp", "LINE"), http.StatusOK)
	get("log trace of a chain, a file and an invalid chain, capped, with context", "/v1/logs/trace",
		q("path", at("rotated/app.log"), "path", at("three.log"), "path", at("broken/x.log"),
			"regexp", "LINE [12]", "max_results", "4", "context", "1"), http.StatusOK)
	get("log trace with the time of each match", "/v1/logs/trace", q("path", at("rotated"), "regexp", "LINE", "time", "true"), http.StatusOK)
	get("log trace with a pattern that does not compile", "/v1/logs/trace", q("path", at("rotated"), "regexp", "a("),
		http.StatusBadRequest)
	get("log trace outside the root", "/v1/logs/trace", q("path", "/etc", "regexp", "a"), http.StatusForbidden)
	get("log trace of a missing path", "/v1/logs/trace", q("path", at("nope.log"), "regexp", "a"), http.StatusNotFound)
	get("log trace without a pattern", "/v1/logs/trace", q("path", at("rotated")), http.StatusUnprocessableEntity)

	get("trace plain", "/v1/trace", q("path", at("app.log"), "regexp", "ERROR"), http.StatusOK)
	get("trace capped, two files, two patterns", "/v1/trace",
		q("path", at("app.log"), "path", at("app.log.gz"), "regexp", "ERROR", "regexp", "WARN", "max_results", "5"), http.StatusOK)
	get("trace a directory, ignoring case", "/v1/trace", q("path", root, "regexp", "traceback", "ignore_case", "true"), http.StatusOK)
	get("trace with context lines", "/v1/trace",
		q("path", at("app.log"), "regexp", "ValueError", "before", "2", "after", "1"), http.StatusOK)
	get("trace without a match", "/v1/trace", q("path", at("app.log"), "regexp", "zzqqxx"), http.StatusOK)
	get("trace an empty directory", "/v1/trace", q("path", at("emptydir"), "regexp", "a"), http.StatusOK)
	get("trace an empty file", "/v1/trace", q("path", at("empty.log"), "regexp", "a"), http.StatusOK)
	get("trace an invalid regex", "/v1/trace", q("path", at("app.log"), "regexp", "a("), http.StatusBadRequest)
	get("trace an invalid PCRE2 pattern", "/v1/trace", q("path", at("app.log"), "regexp", "(", "pcre2", "true"), http.StatusBadRequest)
	get("trace a missing file", "/v1/trace", q("path", at("nope.log"), "regexp", "a"), http.StatusNotFound)
	get("trace outside the root", "/v1/trace", q("path", "/etc/hosts", "regexp", "a"), http.StatusForbidden)
	get("trace without a pattern", "/v1/trace", q("path", at("app.log")), http.StatusUnprocessableEntity)
	get("trace with the time of each match", "/v1/trace", q("path", at("app.log"), "regexp", "ERROR", "time", "true"), http.StatusOK)
	get("trace with times of a file without timestamps", "/v1/trace", q("path", at("seven.log"), "regexp", ".", "time", "yes"), http.StatusOK)
	get("trace with a bad boolean", "/v1/trace", q("path", at("app.log"), "regexp", "a", "ignore_case", "maybe"),
		http.StatusUnprocessableEntity)

	get("samples by line with context", "/v1/samples", q("path", at("app.log"), "lines", "100,200-205", "context", "2"), http.StatusOK)
	get("samples by offset", "/v1/samples", q("path", at("app.log"), "offsets", "0,5000"), http.StatusOK)
	get("samples of a gzip file", "/v1/samples", q("path", at("app.log.gz"), "lines", "2500"), http.StatusOK)
	get("samples of the 3-line file", "/v1/samples", q("path", at("three.log"), "lines", "1-3"), http.StatusOK)
	get("samples past the end", "/v1/samples", q("path", at("seven.log"), "lines", "99"), 0)
	get("samples without lines or offsets", "/v1/samples", q("path", at("app.log")), http.StatusBadRequest)
	get("samples with both lines and offsets", "/v1/samples", q("path", at("app.log"), "lines", "1", "offsets", "0"),
		http.StatusBadRequest)
	get("samples outside the root", "/v1/samples", q("path", "/etc/hosts", "lines", "1"), http.StatusForbidden)
	get("samples of a missing file", "/v1/samples", q("path", at("nope.log"), "lines", "1"), http.StatusNotFound)
	get("samples without a path", "/v1/samples", q("lines", "1"), http.StatusUnprocessableEntity)
	// An answer of more lines than RX_SAMPLES_MAX_LINES allows.
	t.Setenv("RX_SAMPLES_MAX_LINES", "1000")
	get("samples over the line limit", "/v1/samples", q("path", at("app.log"), "lines", "1-1001"), http.StatusBadRequest)
	t.Setenv("RX_SAMPLES_MAX_LINES", "")
	get("samples by time, a single time and a range", "/v1/samples",
		q("path", at("timed.log"), "timestamps", "2031-12-17T07:01:00", "timestamps", "07:02:00..07:02:05"), http.StatusOK)
	get("samples with lines before the first timestamp", "/v1/samples", q("path", at("traced.log"), "lines", "1-6"), http.StatusOK)
	get("samples by time past the last line", "/v1/samples", q("path", at("timed.log"), "timestamps", "2032-01-08"), http.StatusOK)
	get("samples by an invalid time", "/v1/samples", q("path", at("timed.log"), "timestamps", "soon"), http.StatusBadRequest)
	get("samples by time and by line", "/v1/samples", q("path", at("timed.log"), "timestamps", "07:01", "lines", "1"),
		http.StatusBadRequest)
	get("samples by time in a file without timestamps", "/v1/samples", q("path", at("three.log"), "timestamps", "07:01"),
		http.StatusBadRequest)
	get("samples by a time of day in a file of two dates", "/v1/samples",
		q("path", at("midnight.log"), "timestamps", "00:00:01"), http.StatusBadRequest)

	get("samples by time in a file zone", "/v1/samples",
		q("path", at("timed.log"), "timestamps", "2031-12-17T07:01:00Z", "file_tz", "Asia/Tokyo"), http.StatusOK)
	get("samples in an invalid file zone", "/v1/samples", q("path", at("timed.log"), "lines", "1", "file_tz", "Mars/Base"),
		http.StatusBadRequest)

	get("time range of a plain file", "/v1/time-range", q("path", at("timed.log")), http.StatusOK)
	get("time range in a file zone", "/v1/time-range", q("path", at("timed.log"), "file_tz", "+05:30"), http.StatusOK)
	get("time range in an invalid file zone", "/v1/time-range", q("path", at("timed.log"), "file_tz", "+25:00"),
		http.StatusBadRequest)
	get("time range of a gzip file without an index", "/v1/time-range", q("path", at("timed.log.gz")), http.StatusOK)
	get("time range of a file without timestamps", "/v1/time-range", q("path", at("three.log")), http.StatusOK)
	get("time range of an indexed gzip file", "/v1/time-range", q("path", at("app.log.gz")), http.StatusOK)
	get("time range of a directory", "/v1/time-range", q("path", at("emptydir")), http.StatusBadRequest)
	get("time range outside the root", "/v1/time-range", q("path", "/etc/hosts"), http.StatusForbidden)
	get("time range of a missing file", "/v1/time-range", q("path", at("nope.log")), http.StatusNotFound)
	get("time range without a path", "/v1/time-range", nil, http.StatusUnprocessableEntity)

	get("index before it is built", "/v1/index", q("path", at("app.log")), http.StatusNotFound)
	get("index outside the root", "/v1/index", q("path", "/etc/hosts"), http.StatusForbidden)
	get("index without a path", "/v1/index", nil, http.StatusUnprocessableEntity)
	indexed := post("index", "/v1/index", map[string]any{"path": at("app.log"), "threshold": 0}, http.StatusOK)
	run.finishTask("finished index task", indexed)
	get("index after it is built", "/v1/index", q("path", at("app.log")), http.StatusOK)
	timedIndex := post("index a timestamped file", "/v1/index", map[string]any{"path": at("timed.log"), "threshold": 0}, http.StatusOK)
	run.finishTask("finished index task of a timestamped file", timedIndex)
	get("index of a timestamped file", "/v1/index", q("path", at("timed.log")), http.StatusOK)
	get("time range of an indexed timestamped file", "/v1/time-range", q("path", at("timed.log")), http.StatusOK)
	post("index a file below the threshold", "/v1/index", map[string]any{"path": at("sub/other.log")}, http.StatusBadRequest)
	folderIndex := post("index every file of a directory", "/v1/index", map[string]any{"path": root, "threshold": 0}, http.StatusOK)
	run.finishTask("finished index task over a directory", folderIndex)
	post("index a missing file", "/v1/index", map[string]any{"path": at("nope.log")}, http.StatusNotFound)
	post("index a file outside the root", "/v1/index", map[string]any{"path": "/etc/hosts", "threshold": 0}, http.StatusForbidden)
	post("index with an unknown field", "/v1/index", map[string]any{"path": at("app.log"), "no_such_field": true},
		http.StatusUnprocessableEntity)
	post("index with a body that is not JSON", "/v1/index", "{not json", http.StatusBadRequest)

	compressed := post("compress", "/v1/compress", map[string]any{
		"input_path": at("app.log"), "output_path": at("app.log.zst"), "frame_size": "16K",
		"compression_level": 3, "build_index": true, "force": true,
	}, http.StatusOK)
	run.finishTask("finished compress task", compressed)
	get("trace a seekable zstd file", "/v1/trace", q("path", at("app.log.zst"), "regexp", "ERROR", "max_results", "3"), http.StatusOK)
	get("samples of a seekable zstd file", "/v1/samples", q("path", at("app.log.zst"), "lines", "2000"), http.StatusOK)
	get("index of a seekable zstd file", "/v1/index", q("path", at("app.log.zst")), http.StatusOK)
	journalIndex := post("index a damaged journal", "/v1/index", map[string]any{"path": at("journal/system.journal"), "threshold": 0}, http.StatusOK)
	run.finishTask("finished index task of a damaged journal", journalIndex)
	get("index of a damaged journal", "/v1/index", q("path", at("journal/system.journal")), http.StatusOK)
	get("tree of a directory of journals", "/v1/tree", q("path", at("journal")), http.StatusOK)
	minimal := post("compress with only input_path", "/v1/compress", map[string]any{"input_path": at("seven.log")}, http.StatusOK)
	run.finishTask("finished minimal compress task", minimal)
	failing := post("compress a truncated gzip file", "/v1/compress",
		map[string]any{"input_path": at("broken.log.gz"), "build_index": false}, http.StatusOK)
	run.finishTask("failed compress task", failing)
	post("compress over an existing output", "/v1/compress", map[string]any{"input_path": at("seven.log")}, http.StatusBadRequest)
	post("compress a seekable zstd file without force", "/v1/compress",
		map[string]any{"input_path": at("app.log.zst"), "output_path": at("again.zst")}, http.StatusBadRequest)
	post("compress a missing file", "/v1/compress", map[string]any{"input_path": at("nope.log")}, http.StatusNotFound)
	post("compress outside the root", "/v1/compress", map[string]any{"input_path": "/etc/hosts"}, http.StatusForbidden)
	post("compress at level 99", "/v1/compress", map[string]any{"input_path": at("three.log"), "compression_level": 99, "force": true},
		http.StatusUnprocessableEntity)

	run.check(apiCall{label: "task that does not exist", method: http.MethodGet, template: "/v1/tasks/{task_id}",
		path: "/v1/tasks/" + unknownTaskID, want: http.StatusNotFound})

	get("signatures", "/v1/signatures", nil, http.StatusOK)
	get("findings before a scan", "/v1/findings", q("path", at("app.log")), http.StatusOK)
	get("findings of a directory", "/v1/findings", q("path", at("emptydir")), http.StatusBadRequest)
	get("findings with a selection that names nothing known", "/v1/findings",
		q("path", at("app.log"), "signatures", "no-such-signature"), http.StatusBadRequest)
	get("findings outside the root", "/v1/findings", q("path", "/etc/hosts"), http.StatusForbidden)
	get("findings of a missing file", "/v1/findings", q("path", at("nope.log")), http.StatusNotFound)
	get("findings without a path", "/v1/findings", nil, http.StatusUnprocessableEntity)
	scan := post("scan a file for signatures", "/v1/findings", map[string]any{"path": at("app.log")}, http.StatusAccepted)
	run.finishTask("finished findings task", scan)
	get("findings after a scan, filtered, with text and ticks", "/v1/findings",
		q("path", at("app.log"), "group", "traceback", "text", "true", "before", "1", "ticks", "10"), http.StatusOK)
	folderScan := post("scan every file of a directory", "/v1/findings", map[string]any{"path": at("sub")}, http.StatusAccepted)
	run.finishTask("finished findings task over a directory", folderScan)
	post("scan outside the root", "/v1/findings", map[string]any{"path": "/etc/hosts"}, http.StatusForbidden)
	post("scan a missing file", "/v1/findings", map[string]any{"path": at("nope.log")}, http.StatusNotFound)
	post("scan without a path", "/v1/findings", map[string]any{}, http.StatusUnprocessableEntity)
	get("trace with signatures", "/v1/trace", q("path", at("app.log"), "signatures", "default"), http.StatusOK)

	// A findings task the manager holds as queued is cancelled without
	// racing a real scan to its end.
	scanned, err := paths.ValidatePathWithinRoots(at("three.log"))
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	heldScan, _, _ := manager.CreateCancellable(scanned, "findings")
	run.check(apiCall{label: "cancel a findings task", method: http.MethodDelete, template: "/v1/tasks/{task_id}",
		path: "/v1/tasks/" + heldScan.TaskID, want: http.StatusOK})
	run.check(apiCall{label: "cancel a task that does not exist", method: http.MethodDelete, template: "/v1/tasks/{task_id}",
		path: "/v1/tasks/" + unknownTaskID, want: http.StatusNotFound})

	// A task the manager holds as queued makes the next request for the
	// same file a conflict, without racing a real task to its end.
	busy, err := paths.ValidatePathWithinRoots(at("three.log"))
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	held, _ := manager.Create(busy, "index")
	post("index while a task runs for the file", "/v1/index", map[string]any{"path": at("three.log"), "threshold": 0},
		http.StatusConflict)
	post("compress while a task runs for the file", "/v1/compress",
		map[string]any{"input_path": at("three.log"), "force": true}, http.StatusConflict)
	run.check(apiCall{label: "cancel an index task", method: http.MethodDelete, template: "/v1/tasks/{task_id}",
		path: "/v1/tasks/" + held.TaskID, want: http.StatusConflict})
	// No worker runs the held task: it ends here, so that the wait for
	// every task at the end of the test does not wait for it.
	manager.Fail(held.TaskID, "held by the test")

	run.requireEveryOperationSucceeded()
}

func TestOpenAPIConformance_TraceWithoutRipgrepAnswersAsDeclared(t *testing.T) {
	ts := httptest.NewServer(NewServer(Config{AppVersion: "conformance-test"}))
	t.Cleanup(ts.Close)
	run := &conformanceRun{t: t, base: ts.URL, contract: loadContract(t), answered: map[string][]int{}}

	run.check(apiCall{label: "trace without ripgrep", method: http.MethodGet, template: "/v1/trace", path: "/v1/trace",
		query: url.Values{"path": {"/tmp/any.log"}, "regexp": {"x"}}, want: http.StatusServiceUnavailable})
}

// A lookup in a file whose index is still being built answers from the
// head of the file with the build's task in index_build when its lines
// lie in the head, and otherwise 202 with the build's task once the
// server's wait runs out. A queued index task the manager holds for the
// file stands in for a long build, so neither answer depends on how
// fast a real one is.
func TestOpenAPIConformance_SamplesWhileTheIndexBuildsAnswersAsDeclared(t *testing.T) {
	t.Setenv("RX_CACHE_DIR", t.TempDir())
	root := conformanceFixtures(t)
	if err := paths.SetSearchRoots([]string{root}); err != nil {
		t.Fatalf("set roots: %v", err)
	}
	t.Cleanup(paths.Reset)
	manager := tasks.New(tasks.Config{})
	ts := httptest.NewServer(NewServer(Config{
		AppVersion: "conformance-test", TaskManager: manager, SamplesIndexWait: 10 * time.Millisecond,
	}))
	t.Cleanup(ts.Close)
	run := &conformanceRun{t: t, base: ts.URL, contract: loadContract(t), answered: map[string][]int{}}

	held, err := paths.ValidatePathWithinRoots(filepath.Join(root, "app.log.gz"))
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	task, _ := manager.Create(held, "index")
	early := run.check(apiCall{label: "samples from the head while the index builds", method: http.MethodGet,
		template: "/v1/samples", path: "/v1/samples",
		query: url.Values{"path": {held}, "lines": {"10"}}, header: http.Header{"Prefer": {"respond-async"}},
		want: http.StatusOK})
	if build, _ := early["index_build"].(map[string]any); build["task_id"] != task.TaskID {
		t.Fatalf("index_build = %v, want the build's task %s", early["index_build"], task.TaskID)
	}

	t.Setenv("RX_SAMPLES_HEAD_MB", "0")
	pending := run.check(apiCall{label: "samples while the index builds", method: http.MethodGet,
		template: "/v1/samples", path: "/v1/samples",
		query: url.Values{"path": {held}, "lines": {"10"}}, header: http.Header{"Prefer": {"respond-async"}},
		want: http.StatusAccepted})
	if pending["task_id"] != task.TaskID {
		t.Fatalf("202 names task %v, want the build's %s", pending["task_id"], task.TaskID)
	}
	run.check(apiCall{label: "the build's task while it runs", method: http.MethodGet, template: "/v1/tasks/{task_id}",
		path: "/v1/tasks/" + task.TaskID, want: http.StatusOK})
}

// A request by global line on a log chain whose index task waits (a
// task holds one of its parts) answers 202 with the chain's task under
// Prefer: respond-async, as declared.
func TestOpenAPIConformance_ChainSamplesWhileTheChainIndexesAnswersAsDeclared(t *testing.T) {
	t.Setenv("RX_CACHE_DIR", t.TempDir())
	root := conformanceFixtures(t)
	if err := paths.SetSearchRoots([]string{root}); err != nil {
		t.Fatalf("set roots: %v", err)
	}
	t.Cleanup(paths.Reset)
	manager := tasks.New(tasks.Config{})
	ts := httptest.NewServer(NewServer(Config{
		AppVersion: "conformance-test", TaskManager: manager, SamplesIndexWait: 10 * time.Millisecond,
	}))
	t.Cleanup(ts.Close)
	t.Cleanup(func() { awaitEveryTask(t, manager) })
	run := &conformanceRun{t: t, base: ts.URL, contract: loadContract(t), answered: map[string][]int{}}

	part, err := paths.ValidatePathWithinRoots(filepath.Join(root, "rotated", "app.log.1"))
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	held, _ := manager.Create(part, "compress")
	pending := run.check(apiCall{label: "log samples while the chain indexes", method: http.MethodGet,
		template: "/v1/logs/samples", path: "/v1/logs/samples",
		query:  url.Values{"path": {filepath.Join(root, "rotated", "app.log")}, "lines": {"2"}},
		header: http.Header{"Prefer": {"respond-async"}}, want: http.StatusAccepted})
	if task, _ := manager.Get(fmt.Sprint(pending["task_id"])); task == nil || task.Operation != chainIndexOperation {
		t.Fatalf("202 names %v, want the chain's index task", pending["task_id"])
	}
	manager.Fail(held.TaskID, "released by the test")
}

// Past the limit on log chain index tasks (here one, the chains' share
// of a build queue of two), a pending chain whose task cannot start
// answers 503 to POST /v1/logs/index and to a samples request by global
// line, as declared. The one place is taken by another chain's task,
// which waits for a compression that holds one of its parts.
func TestOpenAPIConformance_ChainsPastTheTaskLimitAnswerAsDeclared(t *testing.T) {
	t.Setenv("RX_CACHE_DIR", t.TempDir())
	root := conformanceFixtures(t)
	if err := paths.SetSearchRoots([]string{root}); err != nil {
		t.Fatalf("set roots: %v", err)
	}
	t.Cleanup(paths.Reset)
	manager := tasks.New(tasks.Config{})
	server := NewServer(Config{AppVersion: "conformance-test", TaskManager: manager})
	server.samplesIndex.maxQueued = 2
	ts := httptest.NewServer(server)
	t.Cleanup(ts.Close)
	t.Cleanup(func() { awaitEveryTask(t, manager) })
	run := &conformanceRun{t: t, base: ts.URL, contract: loadContract(t), answered: map[string][]int{}}

	part, err := paths.ValidatePathWithinRoots(filepath.Join(root, "rotated", "app.log.1"))
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	held, _ := manager.Create(part, "compress")
	t.Cleanup(func() { manager.Fail(held.TaskID, "released by the test") })
	run.check(apiCall{label: "log chain whose index task takes the one place", method: http.MethodGet,
		template: "/v1/logs/chain", path: "/v1/logs/chain",
		query: url.Values{"path": {filepath.Join(root, "rotated", "app.log")}}, want: http.StatusOK})
	second := filepath.Join(root, "second")
	if err := os.Mkdir(second, 0o750); err != nil {
		t.Fatal(err)
	}
	writeIndexChain(t, second, []chainPartFile{{name: "app.log.1"}, {name: "app.log"}}, 2, chainStart)
	handle := filepath.Join(second, "app.log")

	run.check(apiCall{label: "index a log chain past the task limit", method: http.MethodPost,
		template: "/v1/logs/index", path: "/v1/logs/index",
		query: url.Values{"path": {handle}}, want: http.StatusServiceUnavailable})
	run.check(apiCall{label: "log samples of a pending chain past the task limit", method: http.MethodGet,
		template: "/v1/logs/samples", path: "/v1/logs/samples",
		query: url.Values{"path": {handle}, "lines": {"1"}}, want: http.StatusServiceUnavailable})
}

func TestContractMismatch_FindsEachKindOfDeparture(t *testing.T) {
	c := loadContract(t)
	const method, template = http.MethodPost, "/v1/compress"
	cases := []struct {
		name      string
		status    int
		mediaType string
		body      string
		conforms  bool
	}{
		{"a conflict body as declared", 409, "application/json", `{"detail":"busy","task_id":"t1"}`, true},
		{"a required property missing", 409, "application/json", `{"detail":"busy"}`, false},
		{"a property of the wrong type", 409, "application/json", `{"detail":"busy","task_id":7}`, false},
		{"null for a property that is not nullable", 409, "application/json", `{"detail":"busy","task_id":null}`, false},
		{"a property the schema does not list", 409, "application/json", `{"detail":"busy","task_id":"t1","extra":1}`, false},
		{"a property name in another case", 409, "application/json", `{"Detail":"busy","task_id":"t1"}`, false},
		{"a status the operation does not declare", 418, "application/json", `{"detail":"teapot"}`, false},
		{"a media type the status does not declare", 409, "text/plain", `{"detail":"busy","task_id":"t1"}`, false},
		{"a body that is not JSON", 409, "application/json", `busy`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			problem := c.mismatch(method, template, tc.status, tc.mediaType, []byte(tc.body))
			if tc.conforms && problem != "" {
				t.Errorf("reported a conforming answer: %s", problem)
			}
			if !tc.conforms && problem == "" {
				t.Error("did not report the departure")
			}
		})
	}
}

func TestOpenAPIConformance_EveryV1OperationAnswersAMissingTokenAsDeclared(t *testing.T) {
	ts := newTokenServer(t, testToken)
	run := &conformanceRun{t: t, base: ts.URL, contract: loadContract(t), answered: map[string][]int{}}

	for _, op := range run.contract.operations() {
		method, template, _ := strings.Cut(op, " ")
		if !strings.HasPrefix(template, "/v1/") {
			continue
		}
		call := apiCall{label: op, method: method, template: template,
			path: strings.ReplaceAll(template, "{task_id}", unknownTaskID), want: http.StatusUnauthorized}
		if method == http.MethodPost {
			call.body = map[string]any{}
		}
		run.check(call)
	}
}

// bodyExcerpt shortens a body for a failure message.
func bodyExcerpt(raw []byte) string {
	const limit = 600
	if len(raw) <= limit {
		return string(raw)
	}
	return string(raw[:limit]) + "…"
}

// keys lists a map's keys in order, for a failure message.
func keys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
