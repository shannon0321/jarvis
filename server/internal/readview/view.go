// Package readview signs conditional reads for one authenticated reader generation.
// Returning a token acknowledges its projection. A token never grants access.
package readview

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"sync"
)

type accessKey struct{}

func WithAccess(ctx context.Context, policy any) context.Context {
	return context.WithValue(ctx, accessKey{}, policy)
}

// Book forgets outstanding versions on eviction or process restart.
type Book struct {
	mu   sync.Mutex
	keys map[string][]byte
	kept []keptView // what recent versions showed, oldest first (Scope.Keep)
}

func (b *Book) Reset(reader string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.keys, reader)
	b.kept = slices.DeleteFunc(b.kept, func(v keptView) bool { return v.reader == reader })
}

type Scope struct {
	key     []byte
	binding string
	book    *Book
	reader  string
}

func (b *Book) Bind(ctx context.Context, reader string, target ...any) Scope {
	b.mu.Lock()
	key := b.keys[reader]
	if key == nil {
		if b.keys == nil || len(b.keys) >= 4096 {
			b.keys = make(map[string][]byte)
		}
		key = make([]byte, 32)
		rand.Read(key)
		b.keys[reader] = key
	}
	b.mu.Unlock()
	return Scope{key: key, binding: Scope{key: key}.Sign(ctx.Value(accessKey{}), reader, target), book: b, reader: reader}
}
func (s Scope) Sign(parts ...any) string {
	h := hmac.New(sha256.New, s.key)
	if err := json.NewEncoder(h).Encode([]any{s.binding, parts}); err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil)[:20])
}
func (s Scope) Bound() bool { return len(s.key) > 0 }

// Bounds on the projections a Book keeps for deltas: the newest ones, none larger than keptBytes.
const (
	keptViews = 256
	keptBytes = 32 << 10
)

// keptView is what one version showed one reader: view names the parameters it was read with, so that a delta only
// compares two reads of the same view.
type keptView struct{ reader, version, view, body string }

// Keep remembers what version showed, for a later Kept of the same view.
func (s Scope) Keep(version, view, body string) {
	if s.book == nil || version == "" || len(body) > keptBytes {
		return
	}
	s.book.mu.Lock()
	defer s.book.mu.Unlock()
	if !hmac.Equal(s.book.keys[s.reader], s.key) {
		return // reset since this scope was bound: the reader no longer holds what it read
	}
	s.book.kept = slices.DeleteFunc(s.book.kept, func(v keptView) bool { return v.reader == s.reader && v.version == version })
	if len(s.book.kept) >= keptViews {
		s.book.kept = slices.Delete(s.book.kept, 0, len(s.book.kept)-keptViews+1)
	}
	s.book.kept = append(s.book.kept, keptView{s.reader, version, view, body})
}

// Kept is what version showed this reader of view, false when it is not (or no longer) known.
func (s Scope) Kept(version, view string) (string, bool) {
	if s.book == nil || version == "" {
		return "", false
	}
	s.book.mu.Lock()
	defer s.book.mu.Unlock()
	for _, v := range s.book.kept {
		if v.reader == s.reader && v.version == version && v.view == view {
			return v.body, true
		}
	}
	return "", false
}

// Delta is what changed from prev to cur, both rendered as blocks: a line that does not start with a space begins one,
// and the indented lines after it belong to it. It lists the blocks cur has that prev did not, then the first line of
// each block that is gone. ok is false when that would not be much shorter than cur, which is then the better answer.
func Delta(prev, cur string) (string, bool) {
	old, now := blocks(prev), blocks(cur)
	left := map[string]int{}
	for _, b := range old {
		left[b]++
	}
	var changed []string
	replaced := map[string]int{}
	for _, b := range now {
		if left[b] > 0 {
			left[b]--
			continue
		}
		changed = append(changed, b)
		replaced[blockKey(b)]++
	}
	var out strings.Builder
	for _, b := range changed {
		out.WriteString(b)
		out.WriteByte('\n')
	}
	for _, b := range old {
		if left[b] == 0 {
			continue
		}
		left[b]--
		if key := blockKey(b); replaced[key] > 0 {
			replaced[key]-- // shown above in its new form
			continue
		}
		first, _, _ := strings.Cut(b, "\n")
		out.WriteString("removed: " + first + "\n")
	}
	if out.Len() > len(cur)*2/3 {
		return "", false
	}
	return out.String(), true
}

func blocks(text string) []string {
	var out []string
	for line := range strings.SplitSeq(strings.TrimRight(text, "\n"), "\n") {
		if len(out) > 0 && (line == "" || line[0] == ' ' || line[0] == '\t') {
			out[len(out)-1] += "\n" + line
			continue
		}
		out = append(out, line)
	}
	return out
}

// blockKey names what a block is about, so that its new form replaces it rather than listing it as removed: its first
// word ("status:", "1.", "todo_…"), with the second for a list item ("- #2", "- box/s1").
func blockKey(block string) string {
	first, _, _ := strings.Cut(block, "\n")
	words := strings.Fields(first)
	switch {
	case len(words) == 0:
		return ""
	case words[0] == "-" && len(words) > 1:
		return words[0] + " " + words[1]
	}
	key, _, _ := strings.Cut(words[0], "=")
	return key
}
