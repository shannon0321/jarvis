package transcript

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type measuredWindow struct {
	*os.File
	bytes int64
}

func (m *measuredWindow) ReadAt(buf []byte, off int64) (int, error) {
	n, err := m.File.ReadAt(buf, off)
	m.bytes += int64(n)
	return n, err
}

func indexedOpen(t testing.TB, path, dir string) int64 {
	t.Helper()
	fh, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	st, err := fh.Stat()
	if err != nil {
		t.Fatal(err)
	}
	src := &measuredWindow{File: fh}
	f := NewParsedFile(path, Sources{IndexDir: func() (string, error) { return dir, nil }})
	if _, ok, err := f.openWindow(src, st.Size()); err != nil || !ok {
		t.Fatalf("window %v %v", ok, err)
	}
	return src.bytes
}

func TestOffsetIndexColdReadsAndRewrites(t *testing.T) {
	defer func(old int64) { windowBytes = old }(windowBytes)
	windowBytes = 32 << 10
	dir := t.TempDir()
	var lines tline
	for i := 0; i < 512; i++ {
		lines.user(fmt.Sprint(i), "", strings.Repeat("x", 512), 512-i)
	}
	lines.toolResult("long", "", "tool", strings.Repeat("y", 1<<16), 2)
	lines.add(rewound().b.String())
	path := writeLines(t, &lines)
	first := indexedOpen(t, path, dir)
	next := indexedOpen(t, path, dir)
	t.Logf("source bytes: %d -> %d", first, next)
	if next*2 >= first {
		t.Fatal("read prefix on second cold open")
	}
	check := func() {
		t.Helper()
		f := NewParsedFile(path, Sources{IndexDir: func() (string, error) { return dir, nil }})
		plain := NewFile(path)
		for _, file := range []*File{plain, f} {
			if _, err := file.Refresh(); err != nil {
				t.Fatal(err)
			}
		}
		if !reflect.DeepEqual(allItems(f), allItems(plain)) {
			t.Fatal("old pages differ")
		}
	}
	check()
	files, _ := filepath.Glob(filepath.Join(dir, "*.idx"))
	if len(files) != 1 {
		t.Fatal(files)
	}
	if err := os.WriteFile(files[0], []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if indexedOpen(t, path, dir) != first {
		t.Fatal("damaged index used")
	}
	st, _ := os.Stat(path)
	body := strings.Replace(lines.b.String(), "xxxxxxxx", "changed!", 1)
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	if indexedOpen(t, path, dir) != first {
		t.Fatal("replacement reused stale index")
	}
	if err := os.Truncate(path, int64(len(body)/2)); err != nil {
		t.Fatal(err)
	}
	check()
}

func BenchmarkOffsetIndexCold(b *testing.B) {
	dir := b.TempDir()
	path := filepath.Join(dir, "sample.jsonl")
	line := "{}" + strings.Repeat(" ", (1<<16)-3) + "\n"
	if err := os.WriteFile(path, []byte(strings.Repeat(line, 1024)), 0600); err != nil {
		b.Fatal(err)
	}
	first := indexedOpen(b, path, dir)
	var n int64
	for b.Loop() {
		n = indexedOpen(b, path, dir)
	}
	b.ReportMetric(float64(first), "scan-B")
	b.ReportMetric(float64(n), "hit-B")
}
