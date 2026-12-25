package node

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/instructionfiles"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// rulesParams is the standing rules text of assistant.prepare and assistant.guest_prepare. A manager sends it as
// rules_md and, for an older node, as claude_md too; a manager from before rules_md sends claude_md alone.
type rulesParams struct {
	RulesMD string `json:"rules_md"`
	// ClaudeMD is the same text under its first name. Deprecated: kept for compatibility with a manager that sends
	// only it; read when RulesMD is empty.
	ClaudeMD string `json:"claude_md"`
}

// rules is the text to write: rules_md, else the legacy claude_md.
func (p rulesParams) rules() string { return cmp.Or(p.RulesMD, p.ClaudeMD) }

// writeAssistantRules replaces the shared rules and Claude's import only when their contents change.
func writeAssistantRules(dir, md string) error {
	if err := writeIfChanged(filepath.Join(dir, "AGENTS.md"), []byte(md)); err != nil {
		return err
	}
	if err := writeIfChanged(filepath.Join(dir, "CLAUDE.md"), []byte("@AGENTS.md\n")); err != nil {
		return err
	}
	return writeOrRemove(filepath.Join(dir, "GEMINI.md"), "")
}

// writeOrRemove writes md to path when it changed, or removes the file when md is empty.
func writeOrRemove(path, md string) error {
	if md == "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return writeIfChanged(path, []byte(md))
}

// instructionsDigest covers the shared rules and, for Claude, the file that imports them.
func instructionsDigest(dir, agent string) string {
	if dir == "" {
		return ""
	}
	names := []string{"AGENTS.md"}
	if agent == "claude" {
		names = append(names, "CLAUDE.md")
	}
	h := sha256.New()
	found := false
	for _, name := range names {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		found = true
		fmt.Fprintf(h, "%s\x00%d\x00", name, len(b))
		h.Write(b)
	}
	if !found {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// instructionsStale reports whether Claude must resume in a fresh process to read the changed standing rules. Codex's
// app-server is left as it is, and an Antigravity conversation runs on its runtime, which reads AGENTS.md again at
// every turn (assistant_runtime.go).
func (p *assistantProc) instructionsStale() bool {
	return p.agent == "claude" && p.cwd != "" && instructionsDigest(p.cwd, p.agent) != p.instructions
}

func (n *Node) prepareInstructionFiles(rel, dir, legacy, system string, sync *assistantwire.InstructionSync) (*assistantwire.InstructionResult, error) {
	if n.dir != "" && identity.IsAssistantDir(rel) {
		out, err := instructionfiles.New(n.stateRoot(), n.logf).Prepare(instructionfiles.Files{
			Dir: dir, LegacyMD: legacy, SystemMD: system, Heading: prompts.RenderAssistantNotesHeading(), Sync: sync,
		})
		if err != nil {
			return nil, err
		}
		if out != nil {
			if sync == nil && out.Conflict != nil {
				data, _ := json.Marshal(out.Conflict)
				return nil, &rpc.Error{Code: assistantwire.CodeInstructionFileConflict, Message: assistantwire.CodeInstructionFileConflict, Data: data}
			}
			if out.Conflict == nil && out.Edit == nil {
				n.prefixObserver().Rules(dir, out.Markdown, "", "", "")
			}
			return &out.InstructionResult, nil
		}
	} else if sync != nil {
		return nil, errors.New("instruction sync requires an assistant state directory")
	}
	if err := writeAssistantRules(dir, legacy); err != nil {
		return nil, err
	}
	n.prefixObserver().Rules(dir, legacy, "", "", "")
	return nil, nil
}
