package modelproto

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type openAIChatDriver struct{}

func (openAIChatDriver) ID() proto.ProtocolID { return proto.ProtocolOpenAIChat }
func (openAIChatDriver) LegacyAliases() []string {
	return []string{"chat", "chat_completions", "openai"}
}
func (openAIChatDriver) DisplayName() string { return "OpenAI Chat Completions" }

func (openAIChatDriver) NormalizeBaseURL(raw string) string {
	return proto.APIBaseURL(raw, string(proto.ProtocolOpenAIChat))
}

func (openAIChatDriver) SupportedAuth() []proto.AuthScheme {
	return []proto.AuthScheme{proto.AuthBearer}
}

func (openAIChatDriver) DefaultAuth() proto.AuthScheme { return proto.AuthBearer }

func (openAIChatDriver) ApplyHeaders(h http.Header, _ proto.AuthScheme, apiKey string, hasBody bool) {
	if hasBody {
		h.Set("content-type", "application/json")
		h.Set("accept", "text/event-stream")
	}
	if apiKey != "" {
		h.Set("authorization", "Bearer "+apiKey)
	}
}

func (d openAIChatDriver) Endpoint(baseURL, path string) string {
	base := d.NormalizeBaseURL(baseURL)
	if strings.HasSuffix(base, "/v1") {
		return base + "/" + path
	}
	return base + "/v1/" + path
}

func (d openAIChatDriver) ModelsEndpoint(baseURL string) string {
	return d.Endpoint(baseURL, "models")
}

func (openAIChatDriver) CapabilityProtocol() string { return "chat_completions" }
func (openAIChatDriver) ProbePath(string) string    { return "chat/completions" }

func (openAIChatDriver) BuildProbePayload(model string) map[string]any {
	return map[string]any{
		"model":      model,
		"messages":   []any{map[string]any{"role": "user", "content": "ping"}},
		"stream":     true,
		"max_tokens": 256,
	}
}

func (openAIChatDriver) VerifyProbeBody(body io.Reader) bool {
	sc := bufio.NewScanner(io.LimitReader(body, 8<<20))
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	finished, hasText := false, false
	var lines []string
	consume := func() (stop, success bool) {
		if len(lines) == 0 {
			return false, false
		}
		data := strings.Join(lines, "\n")
		lines = nil
		if strings.TrimSpace(data) == "[DONE]" {
			return true, hasText
		}
		var event struct {
			Error   json.RawMessage `json:"error"`
			Choices []struct {
				Index        int    `json:"index"`
				FinishReason string `json:"finish_reason"`
				Delta        struct {
					Content string `json:"content"`
					Refusal string `json:"refusal"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(data), &event) != nil || len(event.Error) > 0 && string(event.Error) != "null" {
			return true, false
		}
		for _, choice := range event.Choices {
			if choice.Index != 0 {
				continue
			}
			if choice.FinishReason == "content_filter" || choice.Delta.Refusal != "" {
				return true, false
			}
			hasText = hasText || strings.TrimSpace(choice.Delta.Content) != ""
			finished = finished || choice.FinishReason != ""
		}
		return false, false
	}
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if stop, success := consume(); stop {
				return success
			}
			continue
		}
		if data, ok := strings.CutPrefix(line, "data:"); ok {
			lines = append(lines, strings.TrimPrefix(data, " "))
		}
	}
	if stop, success := consume(); stop {
		return sc.Err() == nil && success
	}
	return sc.Err() == nil && finished && hasText
}

func (openAIChatDriver) ParseModelsPage(raw []byte) ([]map[string]any, string, bool, bool) {
	return parseDataModelsPage(raw)
}
