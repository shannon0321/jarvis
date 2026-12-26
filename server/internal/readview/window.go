package readview

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const Lifetime = 5 * time.Minute

// Window limits content bytes before JSON escaping. A tail cursor walks backwards.
type Window struct {
	Max    int    `json:"max_bytes"`
	View   string `json:"view"`
	Cursor string `json:"cursor"`
}

func (w Window) Active() bool { return w != (Window{}) }
func (w Window) Validate() error {
	if w.Max < 0 || w.Max > 65536 || w.Max > 0 && w.Max < 4 || w.View != "" && w.View != "head" && w.View != "tail" || len(w.Cursor) > 256 {
		return errors.New("use max_bytes 4..65536 and view head or tail")
	}
	return nil
}

type Page struct {
	Text    string `json:"text,omitempty"`
	Offset  int    `json:"offset"`
	Total   int    `json:"total_bytes"`
	Omitted int    `json:"omitted_bytes"`
	Next    string `json:"next_cursor,omitempty"`
}

func (w Window) ID() string { id, _, _ := strings.Cut(w.Cursor, "."); return id }

func (w Window) Slice(data, id string, scope Scope, now time.Time) (Page, error) {
	if err := w.Validate(); err != nil {
		return Page{}, err
	}
	if len(data) > 4<<20 {
		return Page{}, errors.New("result exceeds 4 MiB; narrow the read")
	}
	n := len(data)
	size := w.Max
	if size == 0 {
		size = 4096
	}
	start, end, expiry := 0, n, now.Add(Lifetime).Unix()
	tail := w.View == "tail"
	sign := func(pos int) string { return scope.Sign(id, pos, expiry, tail, data) }
	if w.Cursor != "" {
		parts := strings.Split(w.Cursor, ".")
		invalid := errors.New("cursor expired, changed or unavailable. For a read-only tool, call again without cursor")
		if len(parts) != 4 || parts[0] != id {
			return Page{}, invalid
		}
		pos, e := strconv.Atoi(parts[1])
		var err error
		expiry, err = strconv.ParseInt(parts[2], 10, 64)
		if e != nil || err != nil || pos <= 0 || pos >= n || expiry <= now.Unix() || parts[3] == "" || parts[3] != sign(pos) {
			return Page{}, invalid
		}
		if tail {
			end = pos
		} else {
			start = pos
		}
	}
	// A valid rune straddles at most UTFMax-1 bytes of the page.
	// Keep the original byte cut if malformed input has no boundary there.
	if tail {
		start = max(0, end-size)
		if start > 0 {
			for pos := start; pos < end && pos-start < utf8.UTFMax; pos++ {
				if utf8.RuneStart(data[pos]) {
					start = pos
					break
				}
			}
		}
	} else {
		end = min(n, start+size)
		if end < n {
			for pos := end; pos > start && end-pos < utf8.UTFMax; pos-- {
				if utf8.RuneStart(data[pos]) {
					end = pos
					break
				}
			}
		}
	}
	p := Page{Text: data[start:end], Offset: start, Total: n, Omitted: n - (end - start)}
	next := end
	if tail {
		next = start
	}
	if next > 0 && next < n {
		p.Next = fmt.Sprintf("%s.%d.%d.%s", id, next, expiry, sign(next))
	}
	return p, nil
}

// Project signs a freshly authorized read. Any content change invalidates the continuation.
func (w Window) Project(data string, scope Scope, now time.Time) (string, error) {
	page, err := w.Slice(data, "v1", scope, now)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(page)
	return string(raw), err
}
