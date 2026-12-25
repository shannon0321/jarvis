package sessions

import (
	"bufio"
	"encoding/json"
	"io"
)

// Scope checks need only the transcript's initial cwd, not its reply text or
// activity tail. Match the metadata scanner's header bound without its tail scan.
const scopeTranscriptHeaderLimit = 256 * 1024

func TranscriptCwd(reader io.Reader) string {
	r := bufio.NewReader(io.LimitReader(reader, scopeTranscriptHeaderLimit))
	for {
		line, err := r.ReadBytes('\n')
		var header struct {
			Type    string `json:"type"`
			Cwd     string `json:"cwd"`
			Payload struct {
				Cwd string `json:"cwd"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &header) == nil {
			if header.Cwd != "" {
				return header.Cwd
			}
			if (header.Type == "session_meta" || header.Type == "turn_context") && header.Payload.Cwd != "" {
				return header.Payload.Cwd
			}
		}
		if err != nil {
			return "" // missing, unreadable or incomplete metadata fails closed.
		}
	}
}
