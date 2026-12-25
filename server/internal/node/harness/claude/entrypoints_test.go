package claude

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The last entrypoint is found wherever its key falls against the chunks read back from the end.
func TestReadEntrypointsAcrossChunks(t *testing.T) {
	dir := t.TempDir()
	for pad := oneShotTail - 64; pad <= oneShotTail+64; pad++ {
		p := filepath.Join(dir, fmt.Sprint(pad)+".jsonl")
		line := `{"type":"assistant","entrypoint":"sdk-cli"}` + "\n" + `{"type":"api-request-blob","blob":"` + strings.Repeat("b", pad) + `"}` + "\n"
		if err := os.WriteFile(p, []byte(`{"type":"user","entrypoint":"sdk-cli"}`+"\n"+line), 0o600); err != nil {
			t.Fatal(err)
		}
		st, _ := os.Stat(p)
		if first, last := readEntrypoints(p, st.Size()); first != "sdk-cli" || last != "sdk-cli" {
			t.Fatalf("pad %d: first %q last %q", pad, first, last)
		}
	}
}
