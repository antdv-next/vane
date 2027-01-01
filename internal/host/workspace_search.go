package host

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	workspaceSearchMaxMatches        = 500
	workspaceSearchMaxFiles          = 150
	workspaceSearchMaxMatchesPerFile = 50
	workspaceSearchMaxFileBytes      = 512 * 1024
	workspaceSearchMaxSnippetRunes   = 220
)

// Traversal budget: the matcher result limits above only bound matches, so a
// query with few hits in a huge tree would otherwise read every file. Overridable
// in tests.
var (
	workspaceSearchMaxScanFiles = 20000
	workspaceSearchMaxScanBytes = int64(200 << 20)
)

var workspaceSearchSkipFiles = map[string]bool{
	".DS_Store": true,
	"Thumbs.db": true,
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

type searchMatcher struct {
	// Fast literal modes avoid Go's NFA regexp engine completely.
	literalCS   []byte         // non-nil for case-sensitive plain literal
	literalCI   []byte         // non-nil for ASCII case-insensitive plain literal (lowercased)
	anchorIdx   int            // rarest byte offset in literalCI for SIMD prefiltering
	re          *regexp.Regexp // fallback for regex, whole-word, or non-ASCII case-insensitive
	needleBytes int
	lineOnly    bool
}

// Approximate ASCII byte frequency rank in source code (lower = rarer),
// matching the memmem/ripgrep rare-byte prefilter heuristic.
var asciiFreqRank = func() [128]uint8 {
	var r [128]uint8
	for i := range r {
		r[i] = 20 // punctuation / digits are relatively rare
	}
	common := " etaoinshrdlcumwfgypbvkjxqz"
	for i := 0; i < len(common); i++ {
		c := common[i]
		rank := uint8(100 - i*3)
		r[c] = rank
		if c >= 'a' && c <= 'z' {
			r[c-('a'-'A')] = rank
		}
	}
	r['\n'] = 95
	r['\t'] = 80
	return r
}()

func pickRareASCIIAnchor(lowerNeedle []byte) int {
	bestIdx := 0
	bestRank := uint8(255)
	for i, b := range lowerNeedle {
		rank := uint8(10)
		if b < 128 {
			rank = asciiFreqRank[b]
		}
		// Non-letters need only ONE bytes.IndexByte call instead of two.
		if b >= 'a' && b <= 'z' {
			rank += 15
		}
		if rank < bestRank {
			bestRank = rank
			bestIdx = i
		}
	}
	return bestIdx
}

func compileSearchMatcher(query string, opts WorkspaceSearchOptions) (*searchMatcher, error) {
	if !opts.Regex && !opts.WholeWord {
		if opts.CaseSensitive {
			b := []byte(query)
			return &searchMatcher{literalCS: b, needleBytes: len(b)}, nil
		}
		if isASCIIString(query) {
			b := []byte(strings.ToLower(query))
			return &searchMatcher{
				literalCI:   b,
				anchorIdx:   pickRareASCIIAnchor(b),
				needleBytes: len(b),
			}, nil
		}
	}
	pattern := query
	if !opts.Regex {
		pattern = regexp.QuoteMeta(query)
	}
	if opts.WholeWord {
		pattern = `\b(?:` + pattern + `)\b`
	}
	if !opts.CaseSensitive {
		pattern = "(?i)" + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, fmt.Errorf("正则表达式无效：%w", err)
	}
	// Whole-file anchors don't see the same boundaries as lines stripped of CRLF.
	lineOnly := opts.Regex && (strings.ContainsAny(query, "^$") || strings.Contains(query, `\A`) || strings.Contains(query, `\z`))
	return &searchMatcher{re: re, lineOnly: lineOnly}, nil
}

func (m *searchMatcher) matchBytes(data []byte) bool {
	if m.literalCS != nil {
		return bytes.Index(data, m.literalCS) >= 0
	}
	if m.literalCI != nil {
		return indexFoldASCIIBytes(data, m.literalCI, m.anchorIdx) >= 0
	}
	return m.re.Match(data)
}

func (m *searchMatcher) findLineIndex(line []byte) (int, int, bool) {
	if m.literalCS != nil {
		i := bytes.Index(line, m.literalCS)
		if i < 0 {
			return 0, 0, false
		}
		return i, i + m.needleBytes, true
	}
	if m.literalCI != nil {
		i := indexFoldASCIIBytes(line, m.literalCI, m.anchorIdx)
		if i < 0 {
			return 0, 0, false
		}
		return i, i + m.needleBytes, true
	}
	loc := m.re.FindIndex(line)
	if loc == nil {
		return 0, 0, false
	}
	return loc[0], loc[1], true
}

// indexFoldASCIIBytes locates lowerNeedle (ASCII lowercase) in data using
// SIMD bytes.IndexByte prefiltering on the rarest byte (at anchorIdx).
func indexFoldASCIIBytes(data, lowerNeedle []byte, anchorIdx int) int {
	n := len(lowerNeedle)
	if n == 0 {
		return 0
	}
	if len(data) < n {
		return -1
	}
	anchor := lowerNeedle[anchorIdx]
	anchorUpper := anchor
	if anchor >= 'a' && anchor <= 'z' {
		anchorUpper = anchor - ('a' - 'A')
	}
	// Valid match start pos satisfies 0 <= pos <= len(data)-n, so the anchor
	// byte at pos+anchorIdx lies in [anchorIdx, len(data)-n+anchorIdx].
	endLimit := len(data) - n + anchorIdx + 1
	for scan := anchorIdx; scan < endLimit; {
		i := bytes.IndexByte(data[scan:endLimit], anchor)
		if anchorUpper != anchor {
			searchEnd := endLimit
			if i >= 0 {
				searchEnd = scan + i
			}
			if j := bytes.IndexByte(data[scan:searchEnd], anchorUpper); j >= 0 {
				i = j
			}
		}
		if i < 0 {
			return -1
		}
		pos := scan + i - anchorIdx
		match := true
		for k := 0; k < n; k++ {
			b := data[pos+k]
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			if b != lowerNeedle[k] {
				match = false
				break
			}
		}
		if match {
			return pos
		}
		scan = pos + anchorIdx + 1
	}
	return -1
}

// parseGlobPatterns splits a comma/semicolon-separated pattern string into
// normalized slash-delimited patterns.
func parseGlobPatterns(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';'
	})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
		p = strings.TrimPrefix(p, "./")
		p = strings.TrimPrefix(p, "/")
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// globToRegexp converts a VS Code-like glob (supporting *, ?, **) into a regexp.
func globToRegexp(pattern string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("(?i)^")
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch c {
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				i++
				if i+1 < len(pattern) && pattern[i+1] == '/' {
					i++
					b.WriteString("(?:.*/)?")
				} else {
					b.WriteString(".*")
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil
	}
	return re
}

type compiledGlob struct {
	hasSlash bool
	re       *regexp.Regexp
}

func compileGlobs(raw string) []compiledGlob {
	patterns := parseGlobPatterns(raw)
	if len(patterns) == 0 {
		return nil
	}
	out := make([]compiledGlob, 0, len(patterns))
	for _, p := range patterns {
		// Allow plain directory or fragment like "web" or "*.ts"
		hasSlash := strings.Contains(p, "/")
		re := globToRegexp(p)
		if re != nil {
			out = append(out, compiledGlob{hasSlash: hasSlash, re: re})
		}
		// If a pattern has no wildcards and looks like a path prefix/segment (e.g. "web/src"),
		// also match anything underneath it.
		if !strings.ContainsAny(p, "*?") {
			subRe := globToRegexp(strings.TrimSuffix(p, "/") + "/**")
			if subRe != nil {
				out = append(out, compiledGlob{hasSlash: true, re: subRe})
			}
		}
	}
	return out
}

func matchesAnyGlob(relSlash string, globs []compiledGlob) bool {
	base := path.Base(relSlash)
	for _, g := range globs {
		if g.hasSlash {
			if g.re.MatchString(relSlash) {
				return true
			}
		} else {
			if g.re.MatchString(base) || g.re.MatchString(relSlash) {
				return true
			}
		}
	}
	return false
}

// buildMatchSnippet trims leading indentation and windows long lines around
// the matched byte range [matchStart, matchEnd], returning exact UTF-16 offsets.
func buildMatchSnippet(line string, matchStart, matchEnd int) (snippet string, startUTF16, endUTF16 int) {
	// Trim leading spaces/tabs while never trimming past matchStart.
	leadBytes := 0
	for leadBytes < matchStart && (line[leadBytes] == ' ' || line[leadBytes] == '\t') {
		leadBytes++
	}
	trimmed := line[leadBytes:]
	mStart := matchStart - leadBytes
	mEnd := matchEnd - leadBytes
	if mStart < 0 {
		mStart = 0
	}
	if mEnd < mStart {
		mEnd = mStart
	}

	// Trim trailing spaces/tabs while never trimming before mEnd.
	trimmedRight := strings.TrimRight(trimmed, " \t")
	if len(trimmedRight) >= mEnd {
		trimmed = trimmedRight
	}

	runeCount := utf8.RuneCountInString(trimmed)
	if runeCount <= workspaceSearchMaxSnippetRunes {
		return trimmed, utf16Len(trimmed[:mStart]), utf16Len(trimmed[:mEnd])
	}

	// Window around match for very long lines (e.g. minified code).
	runes := []rune(trimmed)
	startRune := utf8.RuneCountInString(trimmed[:mStart])
	endRune := utf8.RuneCountInString(trimmed[:mEnd])

	const leftContext = 48
	winStart := startRune - leftContext
	if winStart < 0 {
		winStart = 0
	}
	winEnd := winStart + workspaceSearchMaxSnippetRunes
	if winEnd > len(runes) {
		winEnd = len(runes)
		winStart = winEnd - workspaceSearchMaxSnippetRunes
		if winStart < 0 {
			winStart = 0
		}
	}
	if endRune > winEnd {
		endRune = winEnd
	}

	var b strings.Builder
	prefixAdded := 0
	if winStart > 0 {
		b.WriteRune('…')
		prefixAdded = 1
	}
	windowStr := string(runes[winStart:winEnd])
	b.WriteString(windowStr)
	if winEnd < len(runes) {
		b.WriteRune('…')
	}

	relStartRune := startRune - winStart
	relEndRune := endRune - winStart
	if relStartRune < 0 {
		relStartRune = 0
	}
	if relEndRune < relStartRune {
		relEndRune = relStartRune
	}
	if relEndRune > len(runes)-winStart {
		relEndRune = len(runes) - winStart
	}
	preMatch := string(runes[winStart : winStart+relStartRune])
	matchStr := string(runes[winStart+relStartRune : winStart+relEndRune])
	sOff := prefixAdded + utf16Len(preMatch)
	eOff := sOff + utf16Len(matchStr)
	return b.String(), sOff, eOff
}

type searchCandidate struct {
	fullPath string
	relSlash string
}

var searchBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, workspaceSearchMaxFileBytes+1)
		return &b
	},
}

func readFileCapped(fullPath string, buf []byte) ([]byte, int64, bool, error) {
	f, err := os.Open(fullPath)
	if err != nil {
		return nil, 0, false, err
	}
	defer f.Close()
	n, err := io.ReadFull(f, buf[:workspaceSearchMaxFileBytes+1])
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, 0, false, err
	}
	if n == 0 || n > workspaceSearchMaxFileBytes {
		return nil, int64(n), false, nil
	}
	return buf[:n], int64(n), true, nil
}

func scanFileMatches(data []byte, m *searchMatcher) ([]WorkspaceSearchMatch, bool) {
	if len(data) == 0 {
		return nil, false
	}
	sample := data
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return nil, false
	}
	// Fast pre-check before expensive full-file UTF-8 validation and line scan.
	if !m.lineOnly && !m.matchBytes(data) {
		return nil, false
	}
	if !utf8.Valid(data) {
		return nil, false
	}

	var fileMatches []WorkspaceSearchMatch
	truncated := false
	lineNum := 1
	for rem := data; ; lineNum++ {
		nl := bytes.IndexByte(rem, '\n')
		var rawLine []byte
		if nl >= 0 {
			rawLine = rem[:nl]
		} else {
			rawLine = rem
		}
		if len(rawLine) > 0 && rawLine[len(rawLine)-1] == '\r' {
			rawLine = rawLine[:len(rawLine)-1]
		}
		if start, end, ok := m.findLineIndex(rawLine); ok {
			lineStr := string(rawLine)
			col := utf16Len(lineStr[:start]) + 1
			matchLen := utf16Len(lineStr[start:end])
			snippet, startOff, endOff := buildMatchSnippet(lineStr, start, end)
			fileMatches = append(fileMatches, WorkspaceSearchMatch{
				Line:   lineNum,
				Column: col,
				Length: matchLen,
				Start:  startOff,
				End:    endOff,
				Text:   snippet,
			})
			if len(fileMatches) >= workspaceSearchMaxMatchesPerFile {
				truncated = true
				break
			}
		}
		if nl < 0 {
			break
		}
		rem = rem[nl+1:]
	}
	return fileMatches, truncated
}

func searchWorkspaceContent(ctx context.Context, root, query string, opts WorkspaceSearchOptions) (WorkspaceSearchResult, error) {
	empty := WorkspaceSearchResult{Files: []WorkspaceSearchFile{}}
	if query == "" {
		return empty, nil
	}
	dir := expandHome(strings.TrimSpace(root))
	if dir == "" {
		return empty, errors.New("未指定工作目录")
	}
	cleanRoot, err := filepath.Abs(filepath.Clean(dir))
	if err != nil {
		return empty, err
	}
	// WalkDir lstat's its root and never follows a symlinked root, which would
	// yield zero results when cwd itself is a link. Resolve it once; symlinks
	// inside the tree are still skipped below.
	if resolved, evalErr := filepath.EvalSymlinks(cleanRoot); evalErr == nil {
		cleanRoot = resolved
	}
	st, err := os.Stat(cleanRoot)
	if err != nil || !st.IsDir() {
		return empty, fmt.Errorf("工作目录不存在：%s", cleanRoot)
	}

	matcher, err := compileSearchMatcher(query, opts)
	if err != nil {
		return empty, err
	}
	includeGlobs := compileGlobs(opts.Include)
	excludeGlobs := compileGlobs(opts.Exclude)

	errStop := errors.New("search limit reached")
	candidates := make([]searchCandidate, 0, 64)
	scannedFiles := 0
	scanTruncated := false

	walkErr := filepath.WalkDir(cleanRoot, func(fullPath string, d fs.DirEntry, err error) error {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil
		}
		if fullPath == cleanRoot {
			return nil
		}

		name := d.Name()
		typ := d.Type()
		if typ&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			if workspaceSkipDirs[name] {
				return filepath.SkipDir
			}
			if len(excludeGlobs) > 0 {
				if rel, relErr := filepath.Rel(cleanRoot, fullPath); relErr == nil {
					relSlash := filepath.ToSlash(rel)
					// Prune only when the exclude glob matches every descendant
					// under this directory (e.g. "dist" or "generated/**"), never
					// when it only matches a file extension like "*.go".
					if matchesAnyGlob(relSlash+"/\x00", excludeGlobs) {
						return filepath.SkipDir
					}
				}
			}
			return nil
		}
		if workspaceSearchSkipFiles[name] {
			return nil
		}
		// Skip non-regular files (FIFOs, sockets, devices) using dirent type
		// without paying a serial lstat syscall per file during WalkDir.
		if typ != 0 && !typ.IsRegular() {
			return nil
		}
		if typ == 0 {
			info, infoErr := d.Info()
			if infoErr != nil || !info.Mode().IsRegular() {
				return nil
			}
		}

		rel, relErr := filepath.Rel(cleanRoot, fullPath)
		if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return nil
		}
		relSlash := filepath.ToSlash(rel)

		if len(includeGlobs) > 0 && !matchesAnyGlob(relSlash, includeGlobs) {
			return nil
		}
		if len(excludeGlobs) > 0 && matchesAnyGlob(relSlash, excludeGlobs) {
			return nil
		}

		scannedFiles++
		if scannedFiles > workspaceSearchMaxScanFiles {
			scanTruncated = true
			return errStop
		}

		candidates = append(candidates, searchCandidate{
			fullPath: fullPath,
			relSlash: relSlash,
		})
		return nil
	})

	if walkErr != nil && !errors.Is(walkErr, errStop) {
		if ctx != nil && ctx.Err() != nil {
			return empty, ctx.Err()
		}
		return empty, walkErr
	}

	res := WorkspaceSearchResult{
		Files:     make([]WorkspaceSearchFile, 0, 16),
		Truncated: scanTruncated,
	}
	if len(candidates) == 0 {
		return res, nil
	}

	workers := runtime.GOMAXPROCS(0)
	if workers > len(candidates) {
		workers = len(candidates)
	}
	if workers < 1 {
		workers = 1
	}

	var (
		nextIdx      atomic.Int64
		hitFiles     atomic.Int64
		hitMatches   atomic.Int64
		scannedBytes atomic.Int64
		mu           sync.Mutex
		wg           sync.WaitGroup
		anyTrunc     atomic.Bool
	)
	if scanTruncated {
		anyTrunc.Store(true)
	}

	workerFn := func() {
		defer wg.Done()
		bufPtr := searchBufPool.Get().(*[]byte)
		buf := *bufPtr
		defer searchBufPool.Put(bufPtr)
		for {
			if ctx != nil && ctx.Err() != nil {
				return
			}
			if hitFiles.Load() >= workspaceSearchMaxFiles || hitMatches.Load() >= workspaceSearchMaxMatches || scannedBytes.Load() > workspaceSearchMaxScanBytes {
				anyTrunc.Store(true)
				return
			}
			idx := int(nextIdx.Add(1) - 1)
			if idx >= len(candidates) {
				return
			}
			cand := candidates[idx]
			data, nBytes, okSize, readErr := readFileCapped(cand.fullPath, buf)
			if readErr != nil || !okSize {
				continue
			}
			if scannedBytes.Add(nBytes) > workspaceSearchMaxScanBytes {
				anyTrunc.Store(true)
				return
			}
			matches, fileTrunc := scanFileMatches(data, matcher)
			if len(matches) == 0 {
				continue
			}
			if fileTrunc {
				anyTrunc.Store(true)
			}
			hitFiles.Add(1)
			hitMatches.Add(int64(len(matches)))
			mu.Lock()
			res.Files = append(res.Files, WorkspaceSearchFile{
				Path:    cand.relSlash,
				Matches: matches,
			})
			mu.Unlock()
		}
	}

	if workers == 1 {
		wg.Add(1)
		workerFn()
	} else {
		wg.Add(workers)
		for i := 0; i < workers; i++ {
			go workerFn()
		}
		wg.Wait()
	}

	if ctx != nil && ctx.Err() != nil {
		return empty, ctx.Err()
	}

	sort.Slice(res.Files, func(i, j int) bool {
		return strings.ToLower(res.Files[i].Path) < strings.ToLower(res.Files[j].Path)
	})

	// Enforce exact deterministic result caps after sorting.
	if len(res.Files) > workspaceSearchMaxFiles {
		res.Files = res.Files[:workspaceSearchMaxFiles]
		anyTrunc.Store(true)
	}
	totalMatches := 0
	keptFiles := 0
	for i := range res.Files {
		rem := workspaceSearchMaxMatches - totalMatches
		if rem <= 0 {
			anyTrunc.Store(true)
			break
		}
		if len(res.Files[i].Matches) > rem {
			res.Files[i].Matches = res.Files[i].Matches[:rem]
			anyTrunc.Store(true)
		}
		totalMatches += len(res.Files[i].Matches)
		keptFiles++
	}
	res.Files = res.Files[:keptFiles]
	res.TotalFiles = len(res.Files)
	res.TotalMatches = totalMatches
	res.Truncated = anyTrunc.Load()
	return res, nil
}
