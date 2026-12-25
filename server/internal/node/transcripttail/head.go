package transcripttail

import (
	"bufio"
	"bytes"
	"io"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/transcript"
)

const (
	// claudeHeadLimit keeps non-Codex head reads bounded to the opening 256 KiB so an
	// oversized opening prompt never lets a later line's cwd stand in for the start folder.
	claudeHeadLimit = 256 << 10
	// codexHeadLimit caps synchronous head scanning for Codex rollouts so an opening
	// UserMessage placed after large instructions and inline base64 images is found quickly.
	codexHeadLimit = 4 << 20
	headBufSize    = 256 << 10
)

var headReaders = sync.Pool{New: func() any { return bufio.NewReaderSize(nil, headBufSize) }}

// ReadHead reads the opening of a transcript up to its first user prompt, returning
// the parsed opening metadata and the first working directory named by the transcript.
// For Codex rollouts (whose opening session_meta line establishes the starting cwd),
// oversized lines such as inline base64 image payloads are skipped without allocating
// so the opening UserMessage line remains visible.
func ReadHead(f io.ReaderAt) (head transcript.Meta, start string) {
	if f == nil {
		return head, ""
	}
	r := headReaders.Get().(*bufio.Reader)
	r.Reset(io.NewSectionReader(f, 0, codexHeadLimit))
	defer func() {
		r.Reset(nil)
		headReaders.Put(r)
	}()
	var seen int64
	long := false
	for {
		line, err := r.ReadSlice('\n')
		seen += int64(len(line))
		if err == bufio.ErrBufferFull {
			if !head.Codex {
				break
			}
			long = true
			continue
		}
		if len(line) > 0 && !long {
			line = bytes.TrimSuffix(line, []byte("\n"))
			if isHeadLine(line) {
				transcript.ParseLine(0, line, &head)
				if start == "" {
					start = head.Cwd
				}
				if head.Cwd != "" && head.FirstUser != "" {
					break
				}
			}
		}
		long = false
		if err != nil || (!head.Codex && seen >= claudeHeadLimit) {
			break
		}
	}
	return head, start
}

func isHeadLine(line []byte) bool {
	return bytes.Contains(line, []byte(`"cwd"`)) ||
		bytes.Contains(line, []byte(`"type":"user"`)) ||
		bytes.Contains(line, []byte(`"type":"UserMessage"`))
}
