package knowledge

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

const (
	nameCheckTimeout  = time.Second
	maxCitedPaths     = 40
	maxBlobScanBytes  = 2 << 20 // skip scanning huge binary/generated blobs
	maxGrepTerms      = 64
	maxReportedNames  = 10
	minBacktickLength = 5
	maxBacktickLength = 90
)

// NameCheck is the outcome of checking a page's code names against its repository checkout.
type NameCheck struct {
	Checked bool
	Repo    string   // short repo name, e.g. "persona"
	SHA     string   // 7-char short commit hash checked against
	Present int      // count of verified code names still present (in place or moved)
	Missing []string // code names present on last_confirmed that are gone from origin/HEAD
}

var (
	// citedPathPattern matches file paths with extensions or 3+ path segments, with optional :line.
	citedPathPattern = lazyre.New(`(?:[A-Za-z0-9_@.-]+/)+[A-Za-z0-9_@.-]+\.[A-Za-z0-9]{1,6}(?::\d+)?|(?:[A-Za-z0-9_@.-]+/){2,}[A-Za-z0-9_@.-]*(?::\d+)?`)
	// projectPrefixPattern strips an enclosing workspace checkout prefix like .../projects/<group>/<repo>/.
	projectPrefixPattern = lazyre.New(`^.*?projects/[^/]+/(?:\.worktrees/)?[^/]+/`)
	// wordRunPattern requires at least 4 consecutive ASCII letters/underscores so numbers/hashes are ignored.
	wordRunPattern = lazyre.New(`[A-Za-z_]{4}`)
	// codeFilePattern excludes bare file paths from candidate code identifiers.
	codeFilePattern = lazyre.New(`^[\w./-]+\.(go|py|ts|tsx|js|jsx|md|json|yaml|yml|rs|sh|toml|sql|css|html)$`)
	// urlPattern removes URLs before path scanning so URL segments are never mistaken for repo paths.
	urlPattern = lazyre.New(`[a-zA-Z][a-zA-Z0-9+.-]*://[^\s)\]>'"]+`)
	// lineSuffixPattern trims trailing :123 or :12-34 line numbers from cited paths.
	lineSuffixPattern = lazyre.New(`:\d+(?:-\d+)?$`)
)

func isPathBoundaryByte(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_' || b == '/' || b == '.' || b == '-'
}

// extractCitedPaths returns deduplicated repository-relative file paths cited in text (at most maxCitedPaths).
func extractCitedPaths(text string) []string {
	cleaned := urlPattern.ReplaceAllString(text, " ")
	locs := citedPathPattern.FindAllStringIndex(cleaned, -1)
	if len(locs) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, loc := range locs {
		if loc[0] > 0 && isPathBoundaryByte(cleaned[loc[0]-1]) {
			continue
		}
		raw := cleaned[loc[0]:loc[1]]
		raw = lineSuffixPattern.ReplaceAllString(raw, "")
		raw = strings.TrimRight(raw, "/.")
		if raw == "" || hasNonRepoPathPrefix(raw) {
			continue
		}
		rel := projectPrefixPattern.ReplaceAllString(raw, "")
		rel = strings.TrimPrefix(rel, "./")
		rel = strings.TrimRight(rel, "/.")
		if rel == "" || strings.HasPrefix(rel, "/") || strings.Contains(rel, "..") || hasNonRepoPathPrefix(rel) {
			continue
		}
		if !seen[rel] {
			seen[rel] = true
			out = append(out, rel)
			if len(out) == maxCitedPaths {
				break
			}
		}
	}
	return out
}

func hasNonRepoPathPrefix(p string) bool {
	lower := strings.ToLower(p)
	for _, prefix := range []string{"http/", "https/", "www.", "refs/", "origin/"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

// extractBacktickNames returns deduplicated single-backtick identifiers/literals (5..90 bytes)
// that look like code names rather than bare filenames.
func extractBacktickNames(text string) []string {
	seen := map[string]bool{}
	var out []string
	for i := 0; i < len(text); i++ {
		if text[i] != '`' {
			continue
		}
		// Skip multi-backtick runs (fences or double-backtick spans).
		if i > 0 && text[i-1] == '`' || i+1 < len(text) && text[i+1] == '`' {
			for i+1 < len(text) && text[i+1] == '`' {
				i++
			}
			continue
		}
		end := -1
		for j := i + 1; j < len(text); j++ {
			if text[j] == '\n' {
				break
			}
			if text[j] == '`' {
				if j+1 < len(text) && text[j+1] == '`' {
					end = -1
				} else {
					end = j
				}
				break
			}
		}
		if end < 0 {
			continue
		}
		tok := text[i+1 : end]
		i = end
		if len(tok) < minBacktickLength || len(tok) > maxBacktickLength {
			continue
		}
		if !wordRunPattern.MatchString(tok) || codeFilePattern.MatchString(tok) {
			continue
		}
		if !seen[tok] {
			seen[tok] = true
			out = append(out, tok)
		}
	}
	return out
}

// pageBodyText joins a Page's section texts for extracting cited paths and code names.
func pageBodyText(p Page) string {
	if len(p.Sections) == 0 {
		return ""
	}
	var b strings.Builder
	for i, s := range p.Sections {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(s.Text)
	}
	return b.String()
}

// hasCodeReferences reports whether p cites both file paths and candidate backtick code names.
func hasCodeReferences(p Page) bool {
	body := pageBodyText(p)
	return len(extractCitedPaths(body)) > 0 && len(extractBacktickNames(body)) > 0
}

// nameSession shares resolved checkouts, repo relations, head commits, file trees and base commits
// across checks (single page on read, or the whole corpus in Doctor).
type nameSession struct {
	engine    *Engine
	checkouts map[string]codeCheckout
	revRepos  map[string][]string // entity_id -> linked repo:* ids (both directions)
	timeout   time.Duration

	mu        sync.Mutex
	heads     map[string]string          // repoID -> full commit oid ("" if unavailable)
	cleanHead map[string]bool            // repoID -> working tree matches heads[repoID] cleanly
	trees     map[string]map[string]bool // repoID -> set of tracked paths at head (built lazily for Doctor)
	bases     map[string]string          // repoID+"\x00"+day -> base commit oid
	batch     bool                       // true in Doctor: cache full ls-tree per repo
}

func (e *Engine) newNameSession(pages []Page, fresh, batch bool) *nameSession {
	raw := e.loadRawCheckouts(fresh)
	cos := matchCheckouts(pages, raw)
	if len(cos) == 0 {
		return nil
	}
	rev := map[string][]string{}
	add := func(entityID, repoID string) {
		if entityID == "" || repoID == "" || cos[repoID].Dir == "" {
			return
		}
		if !slices.Contains(rev[entityID], repoID) {
			rev[entityID] = append(rev[entityID], repoID)
		}
	}
	for _, p := range pages {
		eid := p.Metadata.EntityID
		if eid == "" {
			continue
		}
		if p.Metadata.EntityType == "repo" {
			add(eid, eid)
		}
		for _, edge := range p.Metadata.Relations {
			from, _, to := parseRelation(eid, edge)
			if strings.HasPrefix(from, "repo:") {
				add(to, from)
			}
			if strings.HasPrefix(to, "repo:") {
				add(from, to)
			}
		}
	}
	timeout := e.nameTimeout
	if timeout <= 0 {
		timeout = nameCheckTimeout
		if batch {
			timeout = 3 * nameCheckTimeout
		}
	}
	return &nameSession{
		engine:    e,
		checkouts: cos,
		revRepos:  rev,
		timeout:   timeout,
		heads:     map[string]string{},
		cleanHead: map[string]bool{},
		trees:     map[string]map[string]bool{},
		bases:     map[string]string{},
		batch:     batch,
	}
}

func (s *nameSession) headRev(ctx context.Context, repoID string) string {
	s.mu.Lock()
	if rev, ok := s.heads[repoID]; ok {
		s.mu.Unlock()
		return rev
	}
	s.mu.Unlock()

	co := s.checkouts[repoID]
	rev := ""
	for _, ref := range []string{"origin/HEAD", "HEAD"} {
		out, err := s.engine.run(ctx, co.Dir, "rev-parse", "--verify", "--quiet", ref)
		if err == nil {
			if trimmed := strings.TrimSpace(out); trimmed != "" {
				rev = trimmed
				break
			}
		}
	}
	s.mu.Lock()
	s.heads[repoID] = rev
	s.mu.Unlock()
	return rev
}

// worktreeMatchesHead reports whether the checkout's tracked working tree files are byte-for-byte
// identical to head (HEAD == head and zero tracked diffs), allowing fast uncompressed `git grep`.
func (s *nameSession) worktreeMatchesHead(ctx context.Context, repoID, head string) bool {
	s.mu.Lock()
	if clean, ok := s.cleanHead[repoID]; ok {
		s.mu.Unlock()
		return clean
	}
	s.mu.Unlock()

	co := s.checkouts[repoID]
	clean := false
	if out, err := s.engine.run(ctx, co.Dir, "rev-parse", "--verify", "--quiet", "HEAD"); err == nil && strings.TrimSpace(out) == head {
		if _, err := s.engine.run(ctx, co.Dir, "diff", "--quiet", "HEAD"); err == nil {
			clean = true
		}
	}
	s.mu.Lock()
	s.cleanHead[repoID] = clean
	s.mu.Unlock()
	return clean
}

func (s *nameSession) repoTree(ctx context.Context, repoID string) map[string]bool {
	s.mu.Lock()
	if tree, ok := s.trees[repoID]; ok {
		s.mu.Unlock()
		return tree
	}
	s.mu.Unlock()

	head := s.headRev(ctx, repoID)
	if head == "" {
		return nil
	}
	out, err := s.engine.run(ctx, s.checkouts[repoID].Dir, "ls-tree", "-r", "--name-only", head)
	if err != nil {
		return nil
	}
	tree := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		if line != "" {
			tree[line] = true
		}
	}
	s.mu.Lock()
	s.trees[repoID] = tree
	s.mu.Unlock()
	return tree
}

func (s *nameSession) baseRev(ctx context.Context, repoID, head, day string) string {
	key := repoID + "\x00" + day
	s.mu.Lock()
	if rev, ok := s.bases[key]; ok {
		s.mu.Unlock()
		return rev
	}
	s.mu.Unlock()

	out, err := s.engine.run(ctx, s.checkouts[repoID].Dir, "rev-list", "-1", "--before="+day+"T23:59:59Z", head)
	rev := ""
	if err == nil {
		rev = strings.TrimSpace(out)
	}
	s.mu.Lock()
	s.bases[key] = rev
	s.mu.Unlock()
	return rev
}

// countPathsInRepo counts how many of paths exist as blobs/trees in repoID at its head ref.
func (s *nameSession) countPathsInRepo(ctx context.Context, repoID string, paths []string) int {
	if s.batch {
		tree := s.repoTree(ctx, repoID)
		n := 0
		for _, p := range paths {
			if tree[p] {
				n++
			}
		}
		return n
	}
	head := s.headRev(ctx, repoID)
	if head == "" {
		return 0
	}
	var inp strings.Builder
	for _, p := range paths {
		inp.WriteString(head)
		inp.WriteByte(':')
		inp.WriteString(p)
		inp.WriteByte('\n')
	}
	out, err := s.engine.gitInput(ctx, s.checkouts[repoID].Dir, inp.String(), "cat-file", "--batch-check=%(objecttype)")
	if err != nil {
		return 0
	}
	n := 0
	for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		if line == "blob" || line == "tree" {
			n++
		}
	}
	return n
}

// resolveRepoAndBlobs picks the checkout for page p and, when single-page resolution narrows to
// one checkout on disk, fetches its head blobs in the same pass to avoid a second cat-file spawn.
func (s *nameSession) resolveRepoAndBlobs(ctx context.Context, p Page, paths []string) (string, map[string]string) {
	linked := s.revRepos[p.Metadata.EntityID]
	if len(linked) == 1 {
		return linked[0], nil
	}
	if len(linked) > 1 {
		if picked := s.pickByPathHits(ctx, linked, paths, 1); picked != "" {
			return picked, nil
		}
	}
	if len(paths) < 2 {
		return "", nil
	}
	candidates := sortedKeys(s.checkouts)
	if !s.batch && len(candidates) > 2 {
		if narrowed := s.prefilterByWorkingTree(candidates, paths); len(narrowed) == 1 {
			repoID := narrowed[0]
			head := s.headRev(ctx, repoID)
			if head == "" {
				return "", nil
			}
			blobs, ok := s.catFileBatch(ctx, s.checkouts[repoID].Dir, head, paths)
			if ok && len(blobs) >= 2 {
				return repoID, blobs
			}
			return "", nil
		} else if len(narrowed) > 0 {
			candidates = narrowed
		}
	}
	return s.pickByPathHits(ctx, candidates, paths, 2), nil
}

func (s *nameSession) pickByPathHits(ctx context.Context, candidates, paths []string, minHits int) string {
	if len(candidates) == 0 {
		return ""
	}
	if !s.batch && len(candidates) > 2 {
		if narrowed := s.prefilterByWorkingTree(candidates, paths); len(narrowed) > 0 {
			candidates = narrowed
		}
	}
	counts := make([]int, len(candidates))
	if s.batch || len(candidates) <= 2 {
		for i, id := range candidates {
			if ctx.Err() != nil {
				return ""
			}
			counts[i] = s.countPathsInRepo(ctx, id, paths)
		}
	} else {
		var wg sync.WaitGroup
		sem := make(chan struct{}, 8)
		for i, id := range candidates {
			wg.Add(1)
			go func(idx int, repoID string) {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
					return
				}
				counts[idx] = s.countPathsInRepo(ctx, repoID, paths)
			}(i, id)
		}
		wg.Wait()
	}
	if ctx.Err() != nil {
		return ""
	}
	bestIdx, best, second := -1, 0, 0
	for i, n := range counts {
		switch {
		case n > best:
			second, best, bestIdx = best, n, i
		case n > second:
			second = n
		}
	}
	if bestIdx >= 0 && best >= minHits && best > second {
		return candidates[bestIdx]
	}
	return ""
}

// prefilterByWorkingTree eliminates checkouts that contain none of the cited relative paths on
// disk, narrowing single-page repo resolution from dozens of checkouts to ~1 in under a millisecond.
func (s *nameSession) prefilterByWorkingTree(candidates, paths []string) []string {
	var kept []string
	for _, id := range candidates {
		dir := s.checkouts[id].Dir
		for _, p := range paths {
			if _, err := os.Stat(filepath.Join(dir, p)); err == nil {
				kept = append(kept, id)
				break
			}
		}
	}
	return kept
}

// MissingNames checks the given knowledge page paths for missing code names against local checkouts
// within a single bounded timeout, returning path -> missing-name count (omitting 0 or unchecked).
func (e *Engine) MissingNames(ctx context.Context, paths []string) map[string]int {
	if len(paths) == 0 || len(e.loadRawCheckouts(false)) == 0 {
		return nil
	}
	want := make(map[string]bool, len(paths))
	for _, p := range paths {
		want[p] = true
	}
	var allPages []Page
	if err := e.view(ctx, func(r repo) error {
		pages, err := e.corpus(ctx, r)
		if err != nil {
			return err
		}
		allPages = pages
		return nil
	}); err != nil || len(allPages) == 0 {
		return nil
	}
	ns := e.newNameSession(allPages, false, false)
	if ns == nil {
		return nil
	}
	var targets []Page
	for _, p := range allPages {
		if want[p.Path] && p.Metadata.Status == "current" && p.Metadata.EntityType != "incident" {
			targets = append(targets, p)
		}
	}
	if len(targets) == 0 {
		return nil
	}
	bounded, cancel := context.WithTimeout(ctx, ns.timeout)
	defer cancel()
	counts := make([]int, len(targets))
	var wg sync.WaitGroup
	for i, p := range targets {
		wg.Add(1)
		go func(idx int, page Page) {
			defer wg.Done()
			nc := ns.checkPage(bounded, page, pageBodyText(page))
			if nc.Checked && len(nc.Missing) > 0 {
				counts[idx] = len(nc.Missing)
			}
		}(i, p)
	}
	wg.Wait()
	var out map[string]int
	for i, n := range counts {
		if n > 0 {
			if out == nil {
				out = map[string]int{}
			}
			out[targets[i].Path] = n
		}
	}
	return out
}

// checkPage verifies a page's cited code names within a strict timeout. Any timeout, missing
// checkout or incomplete history returns an unchecked NameCheck with zero error.
func (s *nameSession) checkPage(ctx context.Context, p Page, body string) NameCheck {
	if s == nil || p.Metadata.Status != "current" || p.Metadata.EntityType == "incident" {
		return NameCheck{}
	}
	paths := extractCitedPaths(body)
	ticks := extractBacktickNames(body)
	if len(paths) == 0 || len(ticks) == 0 {
		return NameCheck{}
	}
	bounded, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	repoID, headBlobs := s.resolveRepoAndBlobs(bounded, p, paths)
	if repoID == "" || bounded.Err() != nil {
		return NameCheck{}
	}
	co := s.checkouts[repoID]
	head := s.headRev(bounded, repoID)
	if head == "" || bounded.Err() != nil {
		return NameCheck{}
	}
	shortSHA := head
	if len(shortSHA) > 7 {
		shortSHA = shortSHA[:7]
	}

	if headBlobs == nil {
		var ok bool
		headBlobs, ok = s.catFileBatch(bounded, co.Dir, head, paths)
		if !ok || bounded.Err() != nil {
			return NameCheck{}
		}
	}
	present := map[string]bool{}
	for _, tok := range ticks {
		for _, content := range headBlobs {
			if strings.Contains(content, tok) {
				present[tok] = true
				break
			}
		}
	}
	var notInHead []string
	for _, tok := range ticks {
		if !present[tok] {
			notInHead = append(notInHead, tok)
		}
	}

	var missing []string
	if len(notInHead) > 0 {
		day := p.Metadata.LastConfirmed
		if _, err := time.Parse(time.DateOnly, day); err != nil {
			// Cannot run confirmed-date baseline without a valid date; report only if every candidate was present.
			return NameCheck{}
		}
		base := s.baseRev(bounded, repoID, head, day)
		if base == "" || bounded.Err() != nil {
			// Incomplete history or timeout: never produce a false alarm.
			return NameCheck{}
		}
		if base != head {
			baseBlobs, ok := s.catFileBatch(bounded, co.Dir, base, paths)
			if !ok || bounded.Err() != nil {
				return NameCheck{}
			}
			var wasInBase []string
			for _, tok := range notInHead {
				for _, content := range baseBlobs {
					if strings.Contains(content, tok) {
						wasInBase = append(wasInBase, tok)
						break
					}
				}
			}
			if len(wasInBase) > 0 {
				if len(wasInBase) > maxGrepTerms {
					wasInBase = wasInBase[:maxGrepTerms]
				}
				foundElsewhere, ok := s.grepFixed(bounded, repoID, head, wasInBase)
				if !ok || bounded.Err() != nil {
					return NameCheck{}
				}
				for _, tok := range wasInBase {
					if foundElsewhere[tok] {
						present[tok] = true
					} else {
						missing = append(missing, tok)
					}
				}
			}
		}
	}
	if len(present) == 0 && len(missing) == 0 {
		return NameCheck{}
	}
	return NameCheck{Checked: true, Repo: co.Name, SHA: shortSHA, Present: len(present), Missing: missing}
}

// catFileBatch reads blobs at rev for paths in a single `git cat-file --batch` call.
func (s *nameSession) catFileBatch(ctx context.Context, dir, rev string, paths []string) (map[string]string, bool) {
	var inp strings.Builder
	for _, p := range paths {
		inp.WriteString(rev)
		inp.WriteByte(':')
		inp.WriteString(p)
		inp.WriteByte('\n')
	}
	out, err := s.engine.gitInput(ctx, dir, inp.String(), "cat-file", "--batch")
	if err != nil {
		return nil, false
	}
	return parseCatFileBatch(out, paths), true
}

// parseCatFileBatch decodes the wire format of `git cat-file --batch`:
// `<oid> <type> <size>\n<size bytes>\n` or `<query> missing\n`.
func parseCatFileBatch(out string, paths []string) map[string]string {
	blobs := map[string]string{}
	r := bufio.NewReader(strings.NewReader(out))
	for _, p := range paths {
		hdr, err := r.ReadString('\n')
		if err != nil {
			break
		}
		fields := strings.Fields(hdr)
		if len(fields) != 3 {
			continue
		}
		objType := fields[1]
		if objType != "blob" && objType != "tree" && objType != "commit" && objType != "tag" {
			continue
		}
		size, err := strconv.Atoi(fields[2])
		if err != nil || size < 0 {
			break
		}
		if objType == "blob" && size <= maxBlobScanBytes {
			buf := make([]byte, size)
			if _, err := io.ReadFull(r, buf); err != nil {
				break
			}
			blobs[p] = string(buf)
		} else {
			if _, err := io.CopyN(io.Discard, r, int64(size)); err != nil {
				break
			}
		}
		// Consume the trailing LF separating batch objects.
		_, _ = r.ReadByte()
	}
	return blobs
}

const grepBatchSize = 4

// grepFixed checks which of terms still appear anywhere in rev using `git grep -F -I -h -o`.
// When the checkout's tracked working tree matches rev cleanly, it searches uncompressed tracked
// files directly; splitting larger term lists into small parallel batches keeps worst-case latency
// well under the 1s read budget even on large repositories.
func (s *nameSession) grepFixed(ctx context.Context, repoID, rev string, terms []string) (map[string]bool, bool) {
	if len(terms) <= grepBatchSize {
		return s.grepFixedBatch(ctx, repoID, rev, terms, s.worktreeMatchesHead(ctx, repoID, rev))
	}
	clean := s.worktreeMatchesHead(ctx, repoID, rev)
	var batches [][]string
	for i := 0; i < len(terms); i += grepBatchSize {
		batches = append(batches, terms[i:min(i+grepBatchSize, len(terms))])
	}
	results := make([]map[string]bool, len(batches))
	oks := make([]bool, len(batches))
	var wg sync.WaitGroup
	sem := make(chan struct{}, min(6, max(1, runtime.NumCPU())))
	for i, batch := range batches {
		wg.Add(1)
		go func(idx int, chunk []string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			results[idx], oks[idx] = s.grepFixedBatch(ctx, repoID, rev, chunk, clean)
		}(i, batch)
	}
	wg.Wait()
	found := map[string]bool{}
	for i, ok := range oks {
		if !ok {
			return nil, false
		}
		for tok := range results[i] {
			found[tok] = true
		}
	}
	return found, true
}

func (s *nameSession) grepFixedBatch(ctx context.Context, repoID, rev string, terms []string, cleanWorktree bool) (map[string]bool, bool) {
	dir := s.checkouts[repoID].Dir
	threads := min(4, max(1, runtime.NumCPU()))
	args := make([]string, 0, 8+2*len(terms))
	args = append(args, "grep", "-F", "-I", "-h", "-o", "--threads="+strconv.Itoa(threads))
	for _, tok := range terms {
		args = append(args, "-e", tok)
	}
	if cleanWorktree {
		args = append(args, "--")
	} else {
		args = append(args, rev, "--")
	}
	out, err := s.engine.run(ctx, dir, args...)
	if err != nil {
		if ctx.Err() != nil {
			return nil, false
		}
		// Exit code 1 from `git grep` means no matches; any other failure aborts gracefully.
		if !isGitExit1(err) {
			return nil, false
		}
		return map[string]bool{}, true
	}
	// git grep -o prints the longest match when two patterns overlap; substring matching against each
	// matched line handles both exact matches and shorter overlapping patterns.
	found := map[string]bool{}
	lines := strings.Split(out, "\n")
	for _, line := range lines {
		if line == "" {
			continue
		}
		for _, tok := range terms {
			if !found[tok] && strings.Contains(line, tok) {
				found[tok] = true
			}
		}
	}
	return found, true
}

func isGitExit1(err error) bool {
	if err == nil {
		return false
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode() == 1
	}
	return strings.Contains(err.Error(), "exit 1)")
}

// gitInput runs git with stdin. When opts.Git was not overridden, it spawns git directly via
// gitCommand; tests can install a custom e.runInput fake to stay in-process.
func (e *Engine) gitInput(ctx context.Context, dir, stdin string, args ...string) (string, error) {
	if e.runInput != nil {
		return e.runInput(ctx, dir, stdin, args...)
	}
	return "", errors.New("git stdin runner unavailable")
}

func runGitInput(ctx context.Context, dir, stdin string, args ...string) (string, error) {
	bounded, cancel := context.WithTimeout(ctx, gitTimeout(args))
	defer cancel()
	cmd := gitCommand(bounded, dir, args)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.Output()
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if bounded.Err() != nil {
			return "", fmt.Errorf("git %s timed out", gitSubcommand(args))
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", fmt.Errorf("git %s failed (exit %d)", gitSubcommand(args), exit.ExitCode())
		}
		return "", fmt.Errorf("git %s could not start", gitSubcommand(args))
	}
	return string(out), nil
}

// formatCheck builds the crisp check header prepended to knowledge_read, and reports whether the
// page has outstanding freshness/dispute debt (missing code names, date-stale, or disputed).
// It never claims a page is "verified".
func formatCheck(p sourcePage, nc NameCheck, now time.Time) (string, bool) {
	m := p.Metadata
	today := now.UTC().Format(time.DateOnly)
	var lines []string
	needsUpdate := false

	if m.Rule != "" {
		if m.Status == "current" && (m.Until == "" || m.Until >= today) {
			if m.LastConfirmed != "" {
				lines = append(lines, fmt.Sprintf("The owner's rule, in force since %s. Only the owner changes it.", m.LastConfirmed))
			} else {
				lines = append(lines, "The owner's rule, in force. Only the owner changes it.")
			}
		} else {
			lines = append(lines, "The owner's rule (ended). Only the owner changes it.")
		}
	}

	if nc.Checked {
		if len(nc.Missing) > 0 {
			needsUpdate = true
			listed := nc.Missing
			suffix := ""
			if len(listed) > maxReportedNames {
				suffix = fmt.Sprintf(" (+%d more)", len(listed)-maxReportedNames)
				listed = listed[:maxReportedNames]
			}
			pronoun := "it was"
			if len(nc.Missing) > 1 {
				pronoun = "they were"
			}
			lines = append(lines, fmt.Sprintf("No longer in %s, though %s on %s: %s%s. Check before you rely on this page, then correct it.",
				nc.Repo, pronoun, m.LastConfirmed, strings.Join(listed, ", "), suffix))
		} else if nc.Present > 0 && m.Rule == "" {
			if nc.Present == 1 {
				lines = append(lines, fmt.Sprintf("1 name on this page is still in %s@%s.", nc.Repo, nc.SHA))
			} else {
				lines = append(lines, fmt.Sprintf("All %d names on this page are still in %s@%s.", nc.Present, nc.Repo, nc.SHA))
			}
		}
	}

	if liveNeedsVerify(m, now) {
		lines = append(lines, fmt.Sprintf("Values seen on %s. Look them up live before you act.", m.LastConfirmed))
	}

	if freshness(p.Page, now) {
		needsUpdate = true
		if len(lines) == 0 {
			lines = append(lines, fmt.Sprintf("Last confirmed on %s (past the freshness window). Check before you rely on this page, then update it.", m.LastConfirmed))
		}
	}

	for _, note := range m.Disputed {
		needsUpdate = true
		if datedDisputePattern.MatchString(note) {
			lines = append(lines, "Disputed "+note)
		} else {
			lines = append(lines, "Disputed: "+note)
		}
	}

	return strings.Join(lines, "\n"), needsUpdate
}

var datedDisputePattern = lazyre.New(`^\d{4}-\d{2}-\d{2}:`)
