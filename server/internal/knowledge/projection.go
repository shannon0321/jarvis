package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"

	"golang.org/x/sync/errgroup"

	"github.com/shannon0321/jarvis/server/internal/db/knowledgeindex"
)

// The index is a derived projection of the checkout: its pages, parsed and tokenized. Writers bring
// it up to date in their SQLite transaction. Readers only read it, and parse in memory what it lacks.

// projectionRules names how a page becomes sections and tokens. Change it with those rules: each
// version keeps an index of its own, because hosts of an older build may share the checkout.
const projectionRules = "4"

// generation names the content of the checkout without reading it: its commit, while Git sees
// nothing on top of it. It is empty for any other checkout, whose files then have to be read.
func (r repo) generation(ctx context.Context) string {
	head, err := r.call(ctx, "rev-parse", "--verify", "HEAD")
	if err != nil || r.clean(ctx) != nil {
		return ""
	}
	return storeRevision(r.Store) + ":" + strings.TrimSpace(head)
}

// searchSnapshot is one state of the corpus, shared by everything that reads or plans against it.
// The Manager keeps the last one while the content it came from, which revision names, is unchanged.
type searchSnapshot struct {
	revision string
	pages    []Page
	ranker   func() preparedSearch
}

func newSnapshot(revision string, pages []Page) searchSnapshot {
	return searchSnapshot{revision, pages, sync.OnceValue(func() preparedSearch { return prepareSearch(pages) })}
}

func (e *Engine) cachedSnapshot() searchSnapshot {
	e.cacheMu.Lock()
	defer e.cacheMu.Unlock()
	return e.cached
}

func (e *Engine) keepSnapshot(snapshot searchSnapshot) {
	e.cacheMu.Lock()
	defer e.cacheMu.Unlock()
	e.cached = snapshot
}

// checkoutFiles is the Markdown and vocabulary of one state of the checkout, read in one pass so
// that parsing need not hold writers off.
type checkoutFiles struct {
	lex   *lexicon
	store string
	names []string
	raw   map[string][]byte
	hash  map[string]string
}

func scanCheckout(ctx context.Context, r repo) (checkoutFiles, error) {
	files := checkoutFiles{store: storeRevision(r.Store), raw: map[string][]byte{}, hash: map[string]string{}}
	root, err := os.OpenRoot(r.Path)
	if err != nil {
		return files, errors.New("could not open knowledge checkout")
	}
	defer root.Close()
	if files.lex, err = corpusLexicon(root); err != nil {
		return files, err
	}
	if r.engine != nil && r.engine.observe != nil {
		files.lex.observe = r.engine.observe
		r.engine.observe("scan", r.Path)
	}
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return errors.New("could not scan knowledge documents")
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() && !corpusDirectory(name) {
			return fs.SkipDir
		}
		if !entry.Type().IsRegular() || !pagePath(name) {
			return nil
		}
		raw, err := root.ReadFile(name)
		if err != nil {
			return errors.New("could not read knowledge document")
		}
		files.names = append(files.names, name)
		files.raw[name] = raw
		files.hash[name] = fmt.Sprintf("%x", sha256.Sum256(raw))
		return nil
	})
	return files, err
}

func (f checkoutFiles) revision() string {
	digest := sha256.New()
	fmt.Fprintf(digest, "%s\x00%s\x00", f.store, f.lex.fingerprint)
	for _, name := range f.names {
		fmt.Fprintf(digest, "%s\x00%s\x00", name, f.hash[name])
	}
	return hex.EncodeToString(digest.Sum(nil))
}

// page turns a parsed file into its indexed form, not yet tokenized.
func (f checkoutFiles) page(r repo, item sourcePage) Page {
	item.Page.Sections = retrievalSections(item)
	page := redactPage(item.Page, r.Path)
	page.lexicon = f.lex
	return page
}

// tokenizeSections computes each section's search fields, once, for every later ranking.
func tokenizeSections(page Page) {
	for i, section := range page.Sections {
		page.Sections[i].Fields = fieldsFor(page, section)
	}
}

// each runs work for every index below n, on every CPU, and returns the first error.
func each(ctx context.Context, n int, work func(i int) error) error {
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(runtime.GOMAXPROCS(0))
	for i := range n {
		group.Go(func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			return work(i)
		})
	}
	return group.Wait()
}

// A stamp records what an indexed page's tokens depend on: the store, the page's bytes and the
// vocabulary.
func (f checkoutFiles) stamp(name string, vocabulary *lexicon) string {
	return f.store + ":" + f.hash[name] + ":" + vocabulary.fingerprint
}

// pages are the files the index does not hold as they are now, parsed and tokenized, by position in
// f.names; stamps and vocabulary are the index's. A page indexed under another vocabulary holds
// unless one of the terms that differ occurs in it: no other term can change how it is cut.
func (f checkoutFiles) pages(ctx context.Context, r repo, stamps map[string]string, vocabulary []byte) ([]*Page, error) {
	indexed, changed := f.lex, []string(nil)
	if vocabulary != nil {
		old, err := decodeLexicon(vocabulary)
		if err != nil {
			return nil, err
		}
		indexed, changed = old, f.lex.differs(old)
	}
	pages := make([]*Page, len(f.names))
	return pages, each(ctx, len(f.names), func(i int) error {
		name := f.names[i]
		held := stamps[name] == f.stamp(name, indexed)
		if held && len(changed) == 0 {
			return nil
		}
		item, err := parsePage(name, string(f.raw[name]))
		if err != nil || held && !uses(item.Page, changed) {
			return err
		}
		page := f.page(r, item)
		tokenizeSections(page)
		pages[i] = &page
		return nil
	})
}

// uses reports whether one of terms occurs in what a page is tokenized from.
func uses(p Page, terms []string) bool {
	return slices.ContainsFunc(p.Sections, func(section Section) bool {
		return slices.ContainsFunc(fieldInputs(p, section), func(input fieldInput) bool {
			return slices.ContainsFunc(terms, func(term string) bool { return strings.Contains(input.text, term) })
		})
	})
}

// reindex brings the index up to the checkout inside the caller's writer transaction, unless it was
// already built from this commit.
func reindex(ctx context.Context, r repo, tx *knowledgeindex.Tx) error {
	built, _, err := tx.Generation(ctx)
	if err != nil || built != "" && built == r.generation(ctx) {
		return err
	}
	return project(ctx, r, tx)
}

// project is reindex for a checkout that has just been changed.
func project(ctx context.Context, r repo, tx *knowledgeindex.Tx) error {
	files, err := scanCheckout(ctx, r)
	if err != nil {
		return err
	}
	previous, err := tx.Stamps(ctx)
	if err != nil {
		return err
	}
	_, vocabulary, err := tx.Generation(ctx)
	if err != nil {
		return err
	}
	pages, err := files.pages(ctx, r, previous, vocabulary)
	if err != nil {
		return err
	}
	var changed []knowledgeindex.Document
	for i, name := range files.names {
		old, stamp := previous[name], files.stamp(name, files.lex)
		delete(previous, name)
		if pages[i] == nil {
			if stamp != old {
				if err := tx.Restamp(ctx, name, stamp); err != nil {
					return err
				}
			}
			continue
		}
		data, err := json.Marshal(pages[i])
		if err != nil {
			return err
		}
		changed = append(changed, knowledgeindex.Document{Path: name, Stamp: stamp, Page: data})
	}
	if err := tx.Update(ctx, changed, sortedKeys(previous)); err != nil {
		return err
	}
	if vocabulary, err = files.lex.encode(); err != nil {
		return err
	}
	// Named after the scan, so that a file edited meanwhile leaves the generation unnamed.
	return tx.SetGeneration(ctx, r.generation(ctx), vocabulary)
}

// indexed is the committed corpus. It only reads: the index in a read-only transaction, and the
// checkout only while no writer can be changing it. While one is, the index alone is the last
// complete version.
func (e *Engine) indexed(ctx context.Context, r repo) (searchSnapshot, error) {
	idx, err := knowledgeindex.OpenReader(ctx, e.indexFile())
	if err != nil {
		return searchSnapshot{}, err
	}
	if idx == nil {
		return e.readIndexed(ctx, r, nil)
	}
	defer idx.Close()
	var snapshot searchSnapshot
	err = idx.View(ctx, func(tx *knowledgeindex.Tx) (err error) {
		snapshot, err = e.readIndexed(ctx, r, tx)
		return err
	})
	return snapshot, err
}

// readIndexed is indexed inside its transaction; tx is nil while the index has not been built.
func (e *Engine) readIndexed(ctx context.Context, r repo, tx *knowledgeindex.Tx) (searchSnapshot, error) {
	var built string
	var vocabulary []byte
	var stamps map[string]string
	pin := func() (err error) {
		if tx == nil {
			return nil
		}
		if built, vocabulary, err = tx.Generation(ctx); err == nil {
			stamps, err = tx.Stamps(ctx)
		}
		return err
	}
	var files *checkoutFiles // what the index may lack; nil when it is all there is to read
	stable, err := r.stable(func() error {
		// The first read pins the index's generation while the checkout cannot move.
		if err := pin(); err != nil || built != "" && built == r.generation(ctx) {
			return err
		}
		scanned, err := scanCheckout(ctx, r)
		files = &scanned
		return err
	})
	if err == nil && !stable {
		if err = pin(); err == nil && vocabulary == nil {
			err = ErrBusy // nothing was ever committed to the index, and this is no time to read files
		}
	}
	if err != nil {
		return searchSnapshot{}, err
	}
	var revision string
	if files != nil {
		revision = "checkout:" + files.revision()
	} else {
		digest := sha256.New()
		for _, name := range sortedKeys(stamps) {
			fmt.Fprintf(digest, "%s\x00%s\x00", name, stamps[name])
		}
		revision = "index:" + hex.EncodeToString(digest.Sum(nil))
	}
	if snapshot := e.cachedSnapshot(); snapshot.revision == revision {
		return snapshot, nil
	}
	var pages []Page
	if files != nil {
		pages, err = files.overlay(ctx, r, tx, stamps, vocabulary)
	} else {
		pages, err = committedPages(ctx, r, tx, vocabulary)
	}
	if err != nil {
		return searchSnapshot{}, err
	}
	snapshot := newSnapshot(revision, pages)
	e.keepSnapshot(snapshot)
	return snapshot, nil
}

// overlay is the checkout's pages: the indexed ones that still hold and the rest parsed in memory.
func (f checkoutFiles) overlay(ctx context.Context, r repo, tx *knowledgeindex.Tx, stamps map[string]string, vocabulary []byte) ([]Page, error) {
	parsed, err := f.pages(ctx, r, stamps, vocabulary)
	if err != nil {
		return nil, err
	}
	var pages []Page
	held := map[string]bool{}
	for i, name := range f.names {
		if parsed[i] == nil {
			held[name] = true
			continue
		}
		pages = append(pages, *parsed[i])
	}
	if len(held) > 0 {
		if err := tx.Pages(ctx, func(data []byte) error {
			var page Page
			if err := json.Unmarshal(data, &page); err != nil {
				return err
			}
			if held[page.Path] {
				page.lexicon = f.lex
				pages = append(pages, page)
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(pages, func(a, b Page) int { return strings.Compare(a.Path, b.Path) })
	return pages, nil
}

// committedPages is the index's last committed generation, with the vocabulary it was built with.
func committedPages(ctx context.Context, r repo, tx *knowledgeindex.Tx, vocabulary []byte) ([]Page, error) {
	lex, err := decodeLexicon(vocabulary)
	if err != nil {
		return nil, err
	}
	if r.engine != nil {
		lex.observe = r.engine.observe
	}
	var pages []Page
	err = tx.Pages(ctx, func(data []byte) error {
		var page Page
		if err := json.Unmarshal(data, &page); err != nil {
			return err
		}
		page.lexicon = lex
		pages = append(pages, page)
		return nil
	})
	return pages, err
}
