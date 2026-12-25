package node

import (
	runtimeadapter "github.com/shannon0321/jarvis/server/internal/node/harness/runtime"
	"path/filepath"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A runtime's title is its own word (#8133). Paseo titles an agent nobody named after its first prompt and keeps any
// title it was given: a rename in its app, the title another agent created it with (create_agent), Persona's rename.
// Its record says nothing of which one a title is, but a title it derived is exactly what its create-agent-title.js
// makes of the prompt, the test Paseo's own workspace naming uses to tell its derived titles from given ones. So the
// row of a runtime session whose conversation is a transcript here counts its title as the first prompt (title_source
// "prompt", which Persona's naming may replace) only when it is that; any other stays of unknown provenance, which
// nothing replaces.

// runtimePromptTitle reports whether title, a runtime session's (its row's own, cwd its folder), is its first prompt as
// Paseo titles an agent after it or as Persona's own companions do (promptTitle), the prompt as the node reads it
// (m.first: one that opens with one of Persona's context blocks is titled after the block's first line), or the folder
// name the bridge stands in with for an agent Paseo has not titled.
func runtimePromptTitle(title, cwd string, m quickMeta) bool {
	if title == "" {
		return false
	}
	return title == runtimeadapter.PaseoPromptTitle(m.first) || title == promptTitle(m.first) || cwd != "" && title == filepath.Base(cwd)
}

// runtimeTitleSource is s's title provenance once it is known whether its title is the first prompt (setRuntimeContext):
// the transcript's word for it unless that is "prompt", which holds only for a title that is that prompt.
func runtimeTitleSource(s *proto.Session, m quickMeta) {
	if s.TitleSource == proto.TitleSourcePrompt && !runtimePromptTitle(s.Title, s.Cwd, m) {
		s.TitleSource = proto.TitleSourceUnknown
	}
}
