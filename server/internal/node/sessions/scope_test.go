package sessions

import (
	"io"
	"strings"
	"testing"
)

type scopeCountingReader struct {
	io.Reader
	read int
}

func (r *scopeCountingReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.read += n
	return n, err
}

func TestNodeSessionScopeCwdReadsOnlyBoundedHeader(t *testing.T) {
	t.Parallel()
	for _, header := range []string{
		`{"type":"user","cwd":"/work","message":{"content":"first"}}`,
		`{"type":"session_meta","payload":{"cwd":"/work"}}`,
	} {
		r := &scopeCountingReader{Reader: strings.NewReader(header + "\n" + strings.Repeat("tail", 2<<20))}
		if got := TranscriptCwd(r); got != "/work" {
			t.Fatalf("cwd: %q", got)
		}
		if r.read > 4096 {
			t.Fatalf("cwd check read activity tail: %d bytes", r.read)
		}
	}
	for _, body := range []string{
		strings.Repeat(" ", scopeTranscriptHeaderLimit) + "\n" + `{"cwd":"/work"}`,
		`{"type":"user","cwd":"/work"`,
		`{"type":"event_msg","payload":{"cwd":"/work"}}`,
	} {
		r := &scopeCountingReader{Reader: strings.NewReader(body)}
		if got := TranscriptCwd(r); got != "" {
			t.Fatalf("invalid or out-of-bound metadata accepted: %q", got)
		}
		if r.read > scopeTranscriptHeaderLimit {
			t.Fatalf("header bound exceeded: %d bytes", r.read)
		}
	}
}
