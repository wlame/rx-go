package findings

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"time"

	"github.com/wlame/rx-go/internal/index"
	"github.com/wlame/rx-go/internal/paths"
	"github.com/wlame/rx-go/internal/signatures"
	"github.com/wlame/rx-go/internal/sigscan"
	"github.com/wlame/rx-go/internal/trace"
)

// errNoCacheDir reports a call that would use the cache without
// ScanOptions.Dir.
var errNoCacheDir = errors.New("findings: no cache directory (ScanOptions.Dir)")

// scheduler runs the scans of one process: it holds the queue of scans
// (at most SetMaxScans at once) and one lock per file, so one scan of a
// file runs at a time. The package functions use defaultScheduler; a
// test makes several to stand for several processes.
type scheduler struct {
	slots *slotLimiter
	files *fileLocks
	// decoded is the read cache of Read; nil (off) until SetReadCache.
	// Go note: an atomic.Pointer lets the server turn it on while no
	// read runs yet and every read load it without a lock.
	decoded atomic.Pointer[readCache]

	// Seams, set by tests only.
	// scanFile is the scan (sigscan.Scan).
	scanFile func(ctx context.Context, file trace.SearchFile, sigs []*signatures.Signature, opts sigscan.Options) (*sigscan.Result, error)
	// wrapSource, when set, wraps every read of the scanned file this
	// package makes itself (the identity's fingerprint).
	wrapSource func(io.ReaderAt) io.ReaderAt
	// afterScan, when set, runs after the scan read the file and before
	// the identity is checked again.
	afterScan func()
	// beforeMeta, when set, runs after the entry files are written and
	// before meta.json; an error stops the write there, as a crash would.
	beforeMeta func() error
	// openCache opens a cache file of a cache directory for reading
	// (openCacheFile, which refuses a link or a special file).
	openCache func(root *os.Root, name string) (io.ReadCloser, error)
	// now is the clock of scanned_at (time.Now).
	now func() time.Time
	// beforeFill and afterFill, when set, run before and after the times
	// of entries without them are read from the file.
	beforeFill, afterFill func()
	// filledBytes counts the bytes of files read for such times.
	filledBytes atomic.Int64
}

// newScheduler returns a scheduler that runs at most maxScans scans at
// once (clamped to 1–64).
func newScheduler(maxScans int) *scheduler {
	return &scheduler{
		slots: newSlotLimiter(maxScans), files: &fileLocks{},
		scanFile: sigscan.Scan, openCache: openCacheFile, now: time.Now,
	}
}

// defaultScheduler is the scheduler of the process, behind Scan, Read
// and Summary. It runs one scan at a time until SetMaxScans says
// otherwise.
var defaultScheduler = newScheduler(1)

// SetMaxScans sets how many scans read files at once in this process,
// clamped to 1–64; until it is called the limit is 1. An entry point
// that runs scans side by side (the HTTP server) calls it once at start
// with RX_MAX_SIGNATURE_SCANS, since this package reads no environment.
// Scans past the limit wait, first come first served; a larger limit
// lets waiting scans start at once.
func SetMaxScans(n int) {
	defaultScheduler.slots.setLimit(n)
}

// SetReadCache turns on the read cache of Read in this process: the
// decoded entries and masked ranges of at most files files and bytes
// bytes of findings, the least recently read file out first, so a
// repeated Read of a file decodes no entry file again (never a stale
// one: see readCache). 0 for either turns it off. The HTTP server calls
// it once at start; the CLI, which reads a file once, leaves it off.
func SetReadCache(files int, bytes int64) {
	defaultScheduler.setReadCache(files, bytes)
}

// setReadCache is SetReadCache on this scheduler.
func (s *scheduler) setReadCache(files int, bytes int64) {
	s.decoded.Store(newReadCache(files, bytes))
}

// Scan answers the findings of sel in file: every signature with a
// current cache entry from the cache, the others from one scan of the
// file, whose entries it then writes. file is pinned and classified
// (trace.ClassifyForSearch); every read of it goes through its pin. cat
// is the loaded catalogue: with opts.MaskSecrets its redacting
// signatures mask every excerpt (opts.Scan.Redactors is replaced by
// that set, redactorsOf, none with masking off) and enter every key,
// and its default set decides the answer's State.
//
// opts.Force scans every selected signature; opts.NoCache and
// opts.Spooled read and write nothing. Within the process one scan of a
// file runs at a time: a second call waits for the first and then scans
// what is still missing. A call that has something to scan waits for a
// place in the queue first (SetMaxScans).
//
// With opts.Times TimesWanted, an entry written without times is not
// scanned again: the time of each of its findings is read from the file,
// and the entry written back with them, as a scan with times writes it.
// That read takes no place in the queue.
//
// The file's identity is taken before the cache is read and again after
// the scan. When the file changed meanwhile, the answer is given and
// nothing is written; when the file is shorter than it was, or its path
// leads to another file, Scan returns an error that names it, since the
// answer could hold offsets past the file's end.
//
// Canceling ctx stops the wait or the scan; Scan then returns ctx.Err()
// and writes nothing. A scan that fails returns its error, which names
// the file, and writes nothing. A cache that cannot be written does not
// fail the call: the answer is given, and the first such failure of the
// process is logged.
func Scan(ctx context.Context, file trace.SearchFile, cat *signatures.Catalogue, sel []*signatures.Signature, opts ScanOptions) (*Answer, error) {
	return defaultScheduler.scan(ctx, file, cat, sel, opts)
}

// Read answers the findings of sel in file from the cache alone; it
// never scans. A selected signature without a current entry is in
// Missing. With opts.NoCache or opts.Spooled every one is missing. It
// reads meta.json, the selected entries, and the file's identity
// (through its pin: a stat and the two 64 KiB windows of the
// fingerprint), and does not wait for a scan that runs. With opts.Times
// TimesWanted, an entry written without times gets them from the file
// first, as for Scan, and is written back. Times that cannot be read are
// an error; a file that changes while they are read is a miss.
func Read(file trace.SearchFile, cat *signatures.Catalogue, sel []*signatures.Signature, opts ScanOptions) (*Answer, error) {
	return defaultScheduler.read(file, cat, sel, opts)
}

// Summary says how much of cat's default set the file pinned by file
// has cached, for the file tree: nil when no entry is current. It reads
// meta.json and nothing else: the file's identity is compared by the
// stat the pin holds (size, mtime, inode, device, ctime), not by the
// fingerprint, which would read the file. Scan and Read compare the
// fingerprint too.
func Summary(file paths.Pinned, cat *signatures.Catalogue, opts ScanOptions) (*FileSummary, error) {
	return defaultScheduler.summary(file, cat, opts)
}

// scan is Scan on this scheduler.
func (s *scheduler) scan(ctx context.Context, file trace.SearchFile, cat *signatures.Catalogue, sel []*signatures.Signature, opts ScanOptions) (*Answer, error) {
	ans, err := s.scanAllTimes(ctx, file, cat, sel, opts)
	if err != nil {
		return nil, err
	}
	return ans.forTimes(opts.Times), nil
}

// scanAllTimes is scan before the times of a request without them are
// left out of the answer.
func (s *scheduler) scanAllTimes(ctx context.Context, file trace.SearchFile, cat *signatures.Catalogue, sel []*signatures.Signature, opts ScanOptions) (*Answer, error) {
	sel = uniqueSignatures(sel)
	scanOpts := s.scanOptions(cat, opts)
	if !opts.usesCache() {
		res, err := s.scanQueued(ctx, file, sel, scanOpts)
		if err != nil {
			return nil, err
		}
		fresh := freshEntries(sel, res, s.scannedAt())
		return newAnswer(cat, sel, fresh, idSet(sel), textOf(res)), nil
	}
	if opts.Dir == "" {
		return nil, errNoCacheDir
	}
	dirName := entryDirName(file.Path())
	// One scan of a file at a time in this scheduler; the lock is taken
	// before the cache is read, so a caller that waited sees what the
	// one before it wrote and scans only what is still missing.
	unlock, err := s.files.lock(ctx, filepath.Join(opts.Dir, dirName))
	if err != nil {
		return nil, err
	}
	// Go note: defer releases the lock when scan returns, on every path.
	defer unlock()

	start, err := s.identityOf(file.Pinned())
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file.Path(), err)
	}
	scope := newKeyScope(cat, opts)
	view := s.loadView(opts.Dir, dirName, start, scope, cat, sel, opts.Scan.Cap)
	missing, unfilled := sel, []*signatures.Signature(nil)
	if !opts.Force {
		missing, unfilled = view.missing(sel), view.withoutTimes(sel, opts.Times)
	}
	if len(missing) == 0 && len(unfilled) == 0 {
		ans := newAnswer(cat, sel, view.entries, view.current, view.text)
		ans.Cached = len(sel)
		return ans, nil
	}

	// written are the entries this call writes: those filled with times,
	// then those it scans.
	written, err := s.fillTimes(ctx, file, view.entries, unfilled, opts)
	if err != nil {
		return nil, err
	}
	// Without a scan, the filled entries describe the text the cache's
	// ranges file records.
	text, fresh := view.text, map[string]cachedEntry{}
	if len(missing) > 0 {
		var res *sigscan.Result
		if res, err = s.scanQueued(ctx, file, missing, scanOpts); err != nil {
			return nil, err
		}
		if s.afterScan != nil {
			s.afterScan()
		}
		text, fresh = textOf(res), freshEntries(missing, res, s.scannedAt())
	}
	unchanged, err := s.unchangedSince(file, start)
	if err != nil {
		return nil, err
	}
	// A cancel that came after the scan ended still writes nothing.
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	// The point of no return: past it the answer is given and, when the
	// file is unchanged, written.
	if opts.MayWrite != nil && !opts.MayWrite() {
		return nil, context.Canceled
	}
	entries, current := view.entries, view.current
	if written == nil {
		written = fresh
	}
	for id, e := range fresh {
		written[id], entries[id] = e, e
		current[id] = true
	}
	if unchanged {
		s.commitLogged(ctx, opts.Dir, dirName, file.Path(), start, scope, slices.Concat(unfilled, missing), written, text)
	}
	// A scan read the whole file, so its ranges and its end are the
	// file's; the entries taken from the cache were masked with the same
	// ranges, since their keys hold the same redacting set and line view,
	// and describe the same text (the identity matched).
	ans := newAnswer(cat, sel, entries, current, text)
	ans.Cached = len(sel) - len(missing)
	return ans, nil
}

// read is Read on this scheduler.
func (s *scheduler) read(file trace.SearchFile, cat *signatures.Catalogue, sel []*signatures.Signature, opts ScanOptions) (*Answer, error) {
	ans, err := s.readAllTimes(file, cat, sel, opts)
	if err != nil {
		return nil, err
	}
	return ans.forTimes(opts.Times), nil
}

// readAllTimes is read before the times of a request without them are
// left out of the answer.
func (s *scheduler) readAllTimes(file trace.SearchFile, cat *signatures.Catalogue, sel []*signatures.Signature, opts ScanOptions) (*Answer, error) {
	sel = uniqueSignatures(sel)
	if !opts.usesCache() {
		return newAnswer(cat, sel, nil, nil, scannedText{}), nil
	}
	if opts.Dir == "" {
		return nil, errNoCacheDir
	}
	root, err := openEntryDir(opts.Dir, entryDirName(file.Path()), false)
	if err != nil {
		// Absent, unsafe (logged) or unreadable: a miss.
		return newAnswer(cat, sel, nil, nil, scannedText{}), nil
	}
	// Go note: defer closes the directory when read returns.
	defer func() { _ = root.Close() }()
	scope := newKeyScope(cat, opts)
	meta, err := s.readMeta(root)
	if err != nil {
		// Absent, or unreadable (readMeta logged it): a miss.
		return newAnswer(cat, sel, nil, nil, scannedText{}), nil
	}
	// The entries are read before the identity is checked. A writer
	// that scanned a changed file wrote its entries after the change,
	// so if any entry read here came from it, the check below sees the
	// change and drops them all. The read cache gives what it holds for
	// the state meta.json records, which the same check then confirms.
	cache := s.decoded.Load()
	reuse := &readReuse{held: cache.lookup(dirOf(file), meta.identity()), fresh: map[string]decodedEntry{}}
	view := s.viewOfReusing(root, meta, scope, cat, sel, opts.Scan.Cap, reuse)
	now, err := s.identityOf(file.Pinned())
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file.Path(), err)
	}
	if !meta.identity().Equal(now) {
		return newAnswer(cat, sel, nil, nil, scannedText{}), nil
	}
	if unfilled := view.withoutTimes(sel, opts.Times); len(unfilled) > 0 {
		// A read has no context of its own, and reads only around the
		// findings (a stream once, up to the last one).
		ctx := context.Background()
		filled, err := s.fillTimes(ctx, file, view.entries, unfilled, opts)
		if err != nil {
			return nil, err
		}
		// The times were read from the file as it is now: when it changed
		// meanwhile, the read is a miss, as it is for a change before it.
		if unchanged, err := s.unchangedSince(file, now); err != nil || !unchanged {
			return newAnswer(cat, sel, nil, nil, scannedText{}), nil
		}
		for id, e := range filled {
			reuse.fresh[id] = decodedEntryOf(meta.Signatures[id].Key, e)
		}
		s.commitLogged(ctx, opts.Dir, dirOf(file), file.Path(), now, scope, unfilled, filled, view.text)
	}
	cache.store(dirOf(file), now, reuse.freshRanges, reuse.fresh)
	ans := newAnswer(cat, sel, view.entries, view.current, view.text)
	ans.Cached = len(ans.Checked)
	return ans, nil
}

// summary is Summary on this scheduler.
func (s *scheduler) summary(file paths.Pinned, cat *signatures.Catalogue, opts ScanOptions) (*FileSummary, error) {
	if opts.Dir == "" {
		return nil, errNoCacheDir
	}
	if file.IsZero() {
		return nil, errors.New("findings: summary of no file")
	}
	root, err := openEntryDir(opts.Dir, entryDirName(file.Path()), false)
	if errors.Is(err, errAbsent) || errors.Is(err, errUnsafeEntry) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	meta, err := s.readMeta(root)
	if isQuietMiss(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !meta.identity().MatchesInfo(file.Info()) {
		return nil, nil
	}
	current := currentInMeta(meta, newKeyScope(cat, opts), cat)
	if len(current) == 0 {
		return nil, nil
	}
	var count int64
	for id := range current {
		count += meta.Signatures[id].Count
	}
	return &FileSummary{State: stateOf(cat, current), Count: count}, nil
}

// scanOptions are the sigscan options of a call: opts.Scan with the
// redacting set of the mode (redactorsOf, the set every key hashes), the
// time mode of the choice of times and, when set, opts.Progress.
func (s *scheduler) scanOptions(cat *signatures.Catalogue, opts ScanOptions) sigscan.Options {
	scanOpts := opts.Scan
	scanOpts.Redactors = redactorsOf(cat, opts)
	scanOpts.TimeMode = sigscan.TimeModeFor(opts.Times)
	if opts.Progress != nil {
		scanOpts.Progress = opts.Progress
	}
	return scanOpts
}

// scanQueued scans sigs once a place in the queue is free, and gives the
// place back when the scan ends.
func (s *scheduler) scanQueued(ctx context.Context, file trace.SearchFile, sigs []*signatures.Signature, opts sigscan.Options) (*sigscan.Result, error) {
	release, err := s.slots.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	res, err := s.scanFile(ctx, file, sigs, opts)
	if err != nil {
		return nil, err
	}
	for _, sig := range sigs {
		if res.BySignature[sig.ID] == nil {
			return nil, fmt.Errorf("%s: the scan returned no result for %s", file.Path(), sig.ID)
		}
	}
	return res, nil
}

// scannedAt is the time a scan's findings are stamped with: UTC, to the
// second, the precision meta.json keeps, so a fresh answer and a later
// read of it carry the same time.
func (s *scheduler) scannedAt() time.Time {
	return s.now().UTC().Truncate(time.Second)
}

// identityOf opens the pinned file, stats it and reads its fingerprint:
// the identity index.SourceIdentity checks, taken through the pin.
func (s *scheduler) identityOf(pin paths.Pinned) (index.SourceIdentity, error) {
	f, err := pin.Open()
	if err != nil {
		return index.SourceIdentity{}, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return index.SourceIdentity{}, err
	}
	var r io.ReaderAt = f
	if s.wrapSource != nil {
		r = s.wrapSource(r)
	}
	return index.IdentityFromReaderAt(r, info), nil
}

// unchangedSince checks the file after a scan against its identity at
// the start. It reports true when the file is unchanged, false when it
// changed but is at least as long (a log that grew: the answer, read
// from the bytes there at the start, is still true of the file), and an
// error naming the file when the path no longer leads to it or it is
// shorter (truncated, as by copytruncate): the answer could name
// offsets past its end.
func (s *scheduler) unchangedSince(file trace.SearchFile, start index.SourceIdentity) (bool, error) {
	now, err := s.identityOf(file.Pinned())
	if err != nil {
		return false, fmt.Errorf("%s: the file changed while it was scanned: %w", file.Path(), err)
	}
	if now.Equal(start) {
		return true, nil
	}
	if now.SizeBytes < start.SizeBytes {
		return false, fmt.Errorf("%s: the file got shorter while it was scanned (%d bytes, was %d)",
			file.Path(), now.SizeBytes, start.SizeBytes)
	}
	return false, nil
}

// cachedEntry is one signature's findings in an answer, with when they
// were scanned and whether they carry their times: each finding's time is
// then the one a scan that reads times gives it. Without times, every
// finding has none.
type cachedEntry struct {
	result    *sigscan.SignatureResult
	scannedAt time.Time
	times     bool
}

// cacheView is what the cache holds for a file: the selected entries it
// could read, the ids of every current entry (selected or not), and the
// file's masked ranges with the end of its scanned text.
type cacheView struct {
	// meta is meta.json as read; nil when it is absent, unreadable, of
	// another version or of another file state.
	meta *metaFile
	// entries are the selected signatures whose entry is current and
	// whose entry file could be read.
	entries map[string]cachedEntry
	// current are the ids of every current entry: the selected ones in
	// entries, and every other one meta.json names with a current key.
	current map[string]bool
	// text is the file's masked ranges and the end of its scanned text,
	// read from its ranges file.
	text scannedText
}

// missing returns the signatures of sel without a usable entry.
func (v cacheView) missing(sel []*signatures.Signature) []*signatures.Signature {
	var out []*signatures.Signature
	for _, sig := range sel {
		if _, ok := v.entries[sig.ID]; !ok {
			out = append(out, sig)
		}
	}
	return out
}

// loadView reads the cache of a file whose identity is start.
func (s *scheduler) loadView(base, dirName string, start index.SourceIdentity, scope keyScope, cat *signatures.Catalogue,
	sel []*signatures.Signature, capSetting int) cacheView {
	empty := cacheView{entries: map[string]cachedEntry{}, current: map[string]bool{}}
	root, err := openEntryDir(base, dirName, false)
	if err != nil {
		return empty
	}
	defer func() { _ = root.Close() }()
	meta, err := s.readMeta(root)
	if err != nil || !meta.identity().Equal(start) {
		return empty
	}
	return s.viewOf(root, meta, scope, cat, sel, capSetting)
}

// viewOf is the view of a meta.json already read: the file's masked
// ranges, the current ids, and the entry file of each selected signature
// that is current, checked against meta.json (its key, as many findings
// as meta.json says it stores, and the same mark of times). An entry file
// that is missing,
// cannot be parsed or does not agree counts as missing, never as an
// error: a writer may be replacing it, and a scan writes it again.
//
// SECURITY: entries are used only together with the ranges: the text of
// a cached finding is masked by them when it is read. When the ranges
// file is missing, unreadable, of another key or not as a scan gives
// it, no entry is current, so the caller scans (or Read answers every
// signature missing).
func (s *scheduler) viewOf(root *os.Root, meta *metaFile, scope keyScope, cat *signatures.Catalogue,
	sel []*signatures.Signature, capSetting int) cacheView {
	return s.viewOfReusing(root, meta, scope, cat, sel, capSetting, nil)
}

// readReuse is what a Read takes from and gives to the read cache: what
// the cache holds for the file's state (held, nil for nothing), and
// what the view decoded from the files (freshRanges, fresh), for the
// cache once the identity is confirmed.
type readReuse struct {
	held        *decodedFile
	freshRanges *decodedRanges
	fresh       map[string]decodedEntry
}

// viewOfReusing is viewOf that takes the ranges and the entries reuse
// holds when they are the ones meta.json names now (the same key and
// count, the same number of stored findings and mark of times), and
// records what it
// decodes from the files in reuse. A nil reuse decodes every file.
func (s *scheduler) viewOfReusing(root *os.Root, meta *metaFile, scope keyScope, cat *signatures.Catalogue,
	sel []*signatures.Signature, capSetting int, reuse *readReuse) cacheView {
	view := cacheView{meta: meta, entries: map[string]cachedEntry{}, current: currentInMeta(meta, scope, cat)}
	if len(view.current) == 0 {
		return view
	}
	text, ok := s.rangesOf(root, meta, scope, reuse)
	if !ok {
		view.current = map[string]bool{}
		return view
	}
	view.text = text
	for _, sig := range sel {
		summary, named := meta.Signatures[sig.ID]
		name, cacheable := entryName(sig.ID)
		if !named || !cacheable || summary.Key != scope.key(sig) {
			delete(view.current, sig.ID)
			continue
		}
		if held, ok := reuse.entry(sig.ID, summary); ok && held.lastLine <= view.text.lines {
			result := &sigscan.SignatureResult{Findings: held.findings, Count: summary.Count, Series: held.series}
			view.entries[sig.ID] = cachedEntry{result: result, scannedAt: summary.ScannedAt, times: held.times}
			view.current[sig.ID] = true
			continue
		}
		var entry entryFile
		err := readJSON(s.openCache, root, name, maxEntryBytes(capSetting), &entry)
		if err != nil || entry.Key != summary.Key || len(entry.Findings) != summary.Stored || int64(summary.Stored) > summary.Count ||
			entry.TimesComputed != summary.TimesComputed || entry.endsPast(view.text.lines) {
			delete(view.current, sig.ID)
			continue
		}
		cached := cachedEntry{result: entry.result(summary.Count), scannedAt: summary.ScannedAt, times: entry.TimesComputed}
		view.entries[sig.ID] = cached
		view.current[sig.ID] = true
		if reuse != nil {
			reuse.fresh[sig.ID] = decodedEntryOf(entry.Key, cached)
		}
	}
	return view
}

// entry returns the entry the read cache holds for id when it is the
// one meta.json names now: the same key, stored count and mark of times.
// So an entry held without times is never given where the file has them.
func (r *readReuse) entry(id string, summary metaEntry) (decodedEntry, bool) {
	if r == nil || r.held == nil {
		return decodedEntry{}, false
	}
	e, ok := r.held.entries[id]
	if !ok || e.key != summary.Key || len(e.findings) != summary.Stored || int64(summary.Stored) > summary.Count ||
		e.times != summary.TimesComputed {
		return decodedEntry{}, false
	}
	return e, true
}

// rangesOf is readRanges that takes the ranges reuse holds when they
// are the ones meta.json and the scope name (the same key and count),
// and records the ranges it decodes in reuse.
func (s *scheduler) rangesOf(root *os.Root, meta *metaFile, scope keyScope, reuse *readReuse) (scannedText, bool) {
	if reuse != nil && reuse.held != nil && reuse.held.ranges != nil {
		r := reuse.held.ranges
		named := meta.MaskedRanges.Key == scope.rangesKey && meta.MaskedRanges.Count == r.count
		if named && r.key == scope.rangesKey {
			return r.text, true
		}
	}
	text, ok := s.readRanges(root, meta, scope)
	if ok && reuse != nil {
		reuse.freshRanges = &decodedRanges{key: meta.MaskedRanges.Key, count: meta.MaskedRanges.Count, text: text}
	}
	return text, ok
}

// dirOf is the read cache's name of a file: its cache directory's name.
func dirOf(file trace.SearchFile) string {
	return entryDirName(file.Path())
}

// readRanges reads the ranges file meta.json names, and reports false
// when it is missing, unreadable, of another key than meta.json and the
// scope give, of another length than meta.json records, or not as a
// scan writes it (rangesFile.text).
func (s *scheduler) readRanges(root *os.Root, meta *metaFile, scope keyScope) (scannedText, bool) {
	var file rangesFile
	err := readJSON(s.openCache, root, rangesName, maxRangesBytes(scope.redactors), &file)
	if err != nil || file.Key != scope.rangesKey || file.Key != meta.MaskedRanges.Key || len(file.Ranges) != meta.MaskedRanges.Count {
		return scannedText{}, false
	}
	return file.text()
}

// currentInMeta returns the ids meta.json names whose key is current
// for the signature of that id in cat. An id cat does not hold is not
// current, and no id is current when meta.json's masked ranges have
// another key than the scope's (or none).
func currentInMeta(meta *metaFile, scope keyScope, cat *signatures.Catalogue) map[string]bool {
	current := map[string]bool{}
	if meta.MaskedRanges.Key != scope.rangesKey {
		return current
	}
	for id, summary := range meta.Signatures {
		if sig, ok := cat.Lookup(id); ok && summary.Key == scope.key(sig) {
			current[id] = true
		}
	}
	return current
}

// readMeta reads meta.json of the cache directory root. A file that is
// absent or of another version is errAbsent; a link or a special file is
// errUnsafeEntry (logged where it was found); one another writer kept
// replacing while it was opened is errReplaced (a race, not logged); one
// that cannot be read or parsed is logged and returned as an error.
func (s *scheduler) readMeta(root *os.Root) (*metaFile, error) {
	var meta metaFile
	path := filepath.Join(root.Name(), metaName)
	err := readJSON(s.openCache, root, metaName, maxMetaBytes, &meta)
	if isQuietMiss(err) {
		return nil, err
	}
	if err != nil {
		slog.Default().Warn("findings_cache_unreadable", "path", path, "error", err.Error())
		return nil, err
	}
	if meta.Version != CacheVersion {
		return nil, errAbsent
	}
	if meta.Signatures == nil {
		meta.Signatures = map[string]metaEntry{}
	}
	return &meta, nil
}

// isQuietMiss reports a cache read that found nothing to use and has
// nothing more to log: the file is absent, unsafe (logged where it was
// found), or kept being replaced by another writer while it was opened.
func isQuietMiss(err error) bool {
	return errors.Is(err, errAbsent) || errors.Is(err, errUnsafeEntry) || errors.Is(err, errReplaced)
}

// commitLogged is commit for a caller that answers whether or not the
// cache could be written: an unsafe directory or lock file was logged
// where it was found, and any other failure is logged here, once per
// process.
func (s *scheduler) commitLogged(ctx context.Context, base, dirName, sourcePath string, start index.SourceIdentity, scope keyScope,
	written []*signatures.Signature, entries map[string]cachedEntry, text scannedText) {
	if err := s.commit(ctx, base, dirName, sourcePath, start, scope, written, entries, text); err != nil && !errors.Is(err, errUnsafeEntry) {
		warnWriteFailed(sourcePath, err)
	}
}

// commit writes the entries of the signatures written (scanned, or given
// the times they lacked) of the file at sourcePath, whose identity was
// start, and the masked ranges and the end of the text the scan read, into
// dir.
//
// The order is what keeps the cache consistent:
//
//  1. take the directory's lock, so no other process writes meanwhile;
//  2. write each new <id>.json, then meta.ranges.json (each a temporary
//     file, then a rename);
//  3. read meta.json again and keep every entry of it, when it still
//     describes the same file: another process may have added
//     signatures since this scan read it;
//  4. write meta.json (a temporary file, then a rename): the commit
//     point, after which readers see the new entries;
//  5. remove the entry files meta.json does not name (left by a crash
//     between 2 and 4, or by an entry that went stale).
//
// A crash before 4 leaves the old meta.json, which names only entry
// files that agree with it (an entry file rewritten in 2 has the same
// key, findings and mark of times, or a key or mark meta.json does not
// name, which a reader counts as missing). Entries of another process that this process sees
// as stale (other settings) are kept as they are: they are overwritten
// when this process scans that signature.
func (s *scheduler) commit(ctx context.Context, base, dirName, sourcePath string, start index.SourceIdentity, scope keyScope,
	written []*signatures.Signature, entries map[string]cachedEntry, text scannedText) error {
	// Every operation below goes through root, the file's directory,
	// checked to be a plain directory and not a link (openEntryDir).
	root, err := openEntryDir(base, dirName, true)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	lock, err := lockDirectory(ctx, root)
	if err != nil {
		return err
	}
	defer lock.release()

	meta := newMeta(sourcePath, start)
	for _, sig := range written {
		name, cacheable := entryName(sig.ID)
		if !cacheable {
			continue // an id no loader gives; its findings are answered, not cached
		}
		e := entries[sig.ID]
		key := scope.key(sig)
		if err := writeJSONAtomic(root, name, entryOf(key, e)); err != nil {
			return err
		}
		meta.Signatures[sig.ID] = metaEntry{Key: key, Count: e.result.Count, Stored: len(e.result.Findings), ScannedAt: e.scannedAt,
			TimesComputed: e.times}
	}
	file := text.fileOf(scope.rangesKey)
	if err := writeJSONAtomic(root, rangesName, file); err != nil {
		return err
	}
	meta.MaskedRanges = rangesMeta{Key: scope.rangesKey, Count: len(file.Ranges)}
	if s.beforeMeta != nil {
		if err := s.beforeMeta(); err != nil {
			return err
		}
	}
	if other, err := s.readMeta(root); err == nil && other.identity().Equal(start) {
		for id, summary := range other.Signatures {
			if _, replaced := meta.Signatures[id]; !replaced {
				meta.Signatures[id] = summary
			}
		}
	}
	if err := writeJSONAtomic(root, metaName, meta); err != nil {
		return err
	}
	removeUnnamed(root, meta, lock.held)
	return nil
}

// writeFailedWarned is set once a failed cache write has been logged,
// so a full disk gives one warning per process, not one per scan.
var writeFailedWarned atomic.Bool

// warnWriteFailed logs the first failed cache write of the process.
func warnWriteFailed(path string, err error) {
	// Go note: CompareAndSwap lets exactly one caller through, however
	// many fail at the same moment.
	if writeFailedWarned.CompareAndSwap(false, true) {
		slog.Default().Warn("findings_cache_write_failed", "path", path, "error", err.Error(),
			"note", "later failures are not logged; scans still answer, uncached")
	}
}

// freshEntries are the entries of the signatures a scan just read. They
// carry their times unless the scan read none: a scan without times that
// a signature raised to every line gives every entry its times.
func freshEntries(sigs []*signatures.Signature, res *sigscan.Result, at time.Time) map[string]cachedEntry {
	out := make(map[string]cachedEntry, len(sigs))
	for _, sig := range sigs {
		out[sig.ID] = cachedEntry{result: res.BySignature[sig.ID], scannedAt: at, times: res.TimeMode != sigscan.TimesOff}
	}
	return out
}

// newAnswer builds the answer of sel from the entries known, the state
// from the ids of every current entry, and the file's masked ranges and
// the end of its scanned text.
func newAnswer(cat *signatures.Catalogue, sel []*signatures.Signature, entries map[string]cachedEntry, current map[string]bool,
	text scannedText) *Answer {
	ans := &Answer{
		State: stateOf(cat, current), Checked: []string{}, Missing: []string{},
		BySignature: map[string]*sigscan.SignatureResult{}, ScannedAt: map[string]time.Time{},
		MaskedRanges: text.ranges, TextLines: text.lines, TextBytes: text.bytes,
	}
	for _, sig := range sel {
		e, ok := entries[sig.ID]
		if !ok {
			ans.Missing = append(ans.Missing, sig.ID)
			continue
		}
		ans.Checked = append(ans.Checked, sig.ID)
		ans.BySignature[sig.ID] = e.result
		ans.ScannedAt[sig.ID] = e.scannedAt
	}
	return ans
}

// stateOf measures the current ids against cat's default set: none
// without a current id, full when every default signature is current,
// partial otherwise. A missing opt-in signature never keeps a file
// from full; a file with only opt-in entries is partial (it was scanned,
// not with the default set).
func stateOf(cat *signatures.Catalogue, current map[string]bool) State {
	if len(current) == 0 {
		return StateNone
	}
	for _, sig := range cat.DefaultSet() {
		if !current[sig.ID] {
			return StatePartial
		}
	}
	return StateFull
}

// uniqueSignatures returns sel with each id once, in first-seen order.
func uniqueSignatures(sel []*signatures.Signature) []*signatures.Signature {
	seen := make(map[string]bool, len(sel))
	out := make([]*signatures.Signature, 0, len(sel))
	for _, sig := range sel {
		if !seen[sig.ID] {
			seen[sig.ID] = true
			out = append(out, sig)
		}
	}
	return out
}

// idSet is the set of the ids of sigs.
func idSet(sigs []*signatures.Signature) map[string]bool {
	out := make(map[string]bool, len(sigs))
	for _, sig := range sigs {
		out[sig.ID] = true
	}
	return out
}
