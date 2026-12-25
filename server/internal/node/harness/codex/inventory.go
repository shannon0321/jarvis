package codex

import (
	"golang.org/x/sync/singleflight"
	"os"
	"path/filepath"
	"strings"
)

type Day struct {
	Path  string
	info  os.FileInfo
	Paths []string
}

func (d Day) List(path string, force bool) Day {
	st, err := os.Stat(path)
	if err != nil {
		return Day{Path: path}
	}
	if !force && d.info != nil && os.SameFile(st, d.info) && st.ModTime().Equal(d.info.ModTime()) {
		return d
	}
	return Day{path, st, GlobRolloutPaths(filepath.Join(path, "rollout-*.jsonl"))}
}

// Header belongs to a physical file generation. An append preserves the header.
type Header struct {
	RolloutMeta
	Info os.FileInfo
}

func (h Header) Matches(st os.FileInfo) bool {
	return h.Info != nil && h.ThreadID != "" && os.SameFile(st, h.Info) && (st.Size() > h.Info.Size() || st.Size() == h.Info.Size() && st.ModTime().Equal(h.Info.ModTime()))
}

func (h Header) Read(path string, st os.FileInfo) Header {
	if h.Matches(st) {
		return Header{h.RolloutMeta, st}
	}
	m, whole := ReadRolloutMeta(path)
	if !whole {
		st = nil
	}
	return Header{m, st}
}

func (h Header) ID(path, id string) string {
	if h.ThreadID != "" {
		return h.ThreadID
	}
	base := filepath.Base(path)
	if strings.HasSuffix(base, id+".jsonl") || strings.HasSuffix(base, id+".jsonl.zst") {
		return id
	}
	return ""
}

type Names struct {
	Current map[string]string
	Former  map[string][]string
}

type Titles struct {
	load  singleflight.Group
	info  os.FileInfo
	names Names
}

func (t *Titles) Read(path string) Names {
	v, _, _ := t.load.Do(path, func() (any, error) {
		st, err := os.Stat(path)
		if err != nil {
			return Names{}, nil
		}
		if t.info == nil || !os.SameFile(st, t.info) || !st.ModTime().Equal(t.info.ModTime()) || st.Size() != t.info.Size() {
			t.names.Current, t.names.Former = ReadThreadTitles(path)
			t.info = st
		}
		return t.names, nil
	})
	return v.(Names)
}
