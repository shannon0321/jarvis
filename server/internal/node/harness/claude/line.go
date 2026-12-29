// Package claude supplies Claude Code's JSONL records to the node transcript reader.
package claude

import "github.com/shannon0321/jarvis/server/internal/transcript"

// CanForkTranscript reports whether a local JSONL copy can back a fork for
// this agent. Legacy terminal sessions can have no agent name.
func CanForkTranscript(agent string) bool {
	return agent == "" || agent == "claude"
}

// Reader decodes JSONL records before the transcript reader projects their shared fields.
type Reader struct{}

func (Reader) DecodeLine(line []byte, out *transcript.ClaudeLine) error {
	if err := transcript.DecodeClaudeLine(line, out); err != nil {
		return err
	}
	result := &out.ToolUseResult
	out.TaskEvidence.ShellID = result.BackgroundTaskID
	out.TaskEvidence.ShellOutputFile = result.OutputFile
	out.TaskEvidence.MonitorID = result.TaskID
	out.TaskEvidence.ResumedAgent = result.ResumedAgentID
	return nil
}
