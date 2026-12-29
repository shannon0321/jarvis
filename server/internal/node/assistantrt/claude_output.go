package assistantrt

import (
	"bufio"
	"encoding/json"
	"io"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/prefixobs"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// ClaudeOutput receives the native stream's events in order. The usage line is borrowed until Usage returns.
type ClaudeOutput interface {
	ShellReady()
	Started()
	InvalidInventory()
	Init(version string, tools, commands []string)
	Compacted(proto.ContextBoundary)
	Tasks(json.RawMessage)
	Control(ControlResponse)
	Command(id, state string)
	Usage(line []byte)
	BackgroundActivity()
	MessageStart(ClaudeRequest)
	Delta(text string, showText, hasToken bool)
	MessageStop()
	Result(failed bool, result string, models map[string]int64)
}

type ClaudeRequest struct {
	Model, ID string
	Tokens    int
	Usage     proto.ContextTelemetry
	Valid     bool
}

type claudeEvent struct {
	Type     string          `json:"type"`
	Subtype  string          `json:"subtype"`
	Tasks    json.RawMessage `json:"tasks"`
	Commands []string        `json:"slash_commands"`
	Tools    []string        `json:"tools"`
	Version  string          `json:"claude_code_version"`
	Response ControlResponse `json:"response"`
	Command  string          `json:"command_uuid"` // command_lifecycle: the user message it is about
	State    string          `json:"state"`        // and what became of it (assistant_queue.go)
	Event    struct {
		Type  string `json:"type"`
		Delta struct {
			Type        string `json:"type"`
			Text        string `json:"text"`
			Thinking    string `json:"thinking"`
			PartialJSON string `json:"partial_json"`
		} `json:"delta"`
		Message struct {
			ID    string `json:"id"`
			Model string `json:"model"`
			Usage struct {
				Input       *int64 `json:"input_tokens"`
				CacheRead   *int64 `json:"cache_read_input_tokens"`
				CacheCreate *int64 `json:"cache_creation_input_tokens"`
			} `json:"usage"`
		} `json:"message"`
	} `json:"event"`
	Compact struct {
		Trigger string `json:"trigger"`
		Pre     *int64 `json:"pre_tokens"`
		Post    *int64 `json:"post_tokens"`
	} `json:"compact_metadata"`
	UsageReport json.RawMessage `json:"usage_report"`
	ModelUsage  map[string]struct {
		Window int64 `json:"contextWindow"`
	} `json:"modelUsage"`
	ParentToolUseID *string                           `json:"parent_tool_use_id"`
	IsError         bool                              `json:"is_error"`
	Result          string                            `json:"result"`
	Synthetic       bool                              `json:"isSynthetic"`
	Replay          bool                              `json:"isReplay"`
	Message         struct{ Content json.RawMessage } `json:"message"`
}

// ReadClaudeOutput decodes output until EOF or an unreadable frame. Malformed JSON invalidates task coverage.
func ReadClaudeOutput(r io.Reader, shellReady string, out ClaudeOutput) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	var answer string
	for sc.Scan() {
		line := sc.Bytes()
		if string(line) == shellReady {
			out.ShellReady()
			continue
		}
		if len(line) == 0 || line[0] != '{' {
			continue // Shell banners are outside the JSON stream.
		}
		var ev claudeEvent
		if json.Unmarshal(line, &ev) != nil {
			out.InvalidInventory()
			continue
		}
		out.Started()
		switch ev.Type {
		case "system":
			switch ev.Subtype {
			case "init":
				out.Init(ev.Version, ev.Tools, ev.Commands)
			case "compact_boundary":
				if ev.ParentToolUseID == nil && !ev.Replay {
					out.Compacted(proto.ContextBoundary{Source: "system.compact_boundary", Trigger: ev.Compact.Trigger, PreTokens: ev.Compact.Pre, PostTokens: ev.Compact.Post})
				}
			case "background_tasks_changed":
				out.Tasks(ev.Tasks)
			}
		case "control_response":
			out.Control(ev.Response)
		case "command_lifecycle":
			out.Command(ev.Command, ev.State)
		case "rate_limit_event", "assistant":
			if ev.Type == "assistant" && !ev.Synthetic && !ev.Replay && ev.ParentToolUseID == nil {
				var content []struct{ Type, Text string }
				_ = json.Unmarshal(ev.Message.Content, &content)
				for _, b := range content {
					if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
						answer = b.Text
					}
				}
			}
			if ev.Type == "rate_limit_event" || ev.UsageReport != nil {
				out.Usage(line)
			}
		case "stream_event":
			ev.stream(out)
		case "result":
			if !ev.IsError && answer != "" {
				ev.Result = answer
			}
			answer = ""
			models := make(map[string]int64, len(ev.ModelUsage))
			for id, usage := range ev.ModelUsage {
				models[id] = usage.Window
			}
			out.Result(ev.IsError, ev.Result, models)
		}
	}
	return sc.Err()
}

func (ev *claudeEvent) stream(out ClaudeOutput) {
	// The subagent's transcript owns its output. Its parent only records activity.
	if ev.ParentToolUseID != nil && *ev.ParentToolUseID != "" {
		out.BackgroundActivity()
		return
	}
	switch ev.Event.Type {
	case "message_start":
		m := ev.Event.Message
		u := m.Usage
		tokens := int(prefixobs.Total(u.Input, u.CacheRead, u.CacheCreate))
		out.MessageStart(ClaudeRequest{
			Model: m.Model, ID: m.ID, Tokens: tokens,
			// Keep the nil check even for an empty parent ID. Impossible gateway measurements
			// carry no context information.
			Valid: ev.ParentToolUseID == nil && (tokens == 0 || transcript.PlausibleContext(tokens, 0)),
			Usage: proto.ContextTelemetry{InputTokens: u.Input, CachedInputTokens: u.CacheRead, CacheWriteTokens: u.CacheCreate},
		})
	case "content_block_delta":
		delta := ev.Event.Delta
		out.Delta(delta.Text, delta.Type == "text_delta", delta.Text != "" || delta.Thinking != "" || delta.PartialJSON != "")
	case "message_stop":
		out.MessageStop()
	}
}
