package modelproto

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type openAIResponsesDriver struct{}

func (openAIResponsesDriver) ID() proto.ProtocolID    { return proto.ProtocolOpenAIResponses }
func (openAIResponsesDriver) LegacyAliases() []string { return []string{"responses"} }
func (openAIResponsesDriver) DisplayName() string     { return "OpenAI Responses" }

func (openAIResponsesDriver) NormalizeBaseURL(raw string) string {
	return proto.APIBaseURL(raw, string(proto.ProtocolOpenAIResponses))
}

func (openAIResponsesDriver) SupportedAuth() []proto.AuthScheme {
	return []proto.AuthScheme{proto.AuthBearer}
}

func (openAIResponsesDriver) DefaultAuth() proto.AuthScheme { return proto.AuthBearer }

func (openAIResponsesDriver) ApplyHeaders(h http.Header, _ proto.AuthScheme, apiKey string, hasBody bool) {
	if hasBody {
		h.Set("content-type", "application/json")
		h.Set("accept", "text/event-stream")
	}
	if apiKey != "" {
		h.Set("authorization", "Bearer "+apiKey)
	}
}

func (d openAIResponsesDriver) Endpoint(baseURL, path string) string {
	base := d.NormalizeBaseURL(baseURL)
	if strings.HasSuffix(base, "/v1") {
		return base + "/" + path
	}
	return base + "/v1/" + path
}

func (d openAIResponsesDriver) ModelsEndpoint(baseURL string) string {
	return d.Endpoint(baseURL, "models")
}

func (openAIResponsesDriver) CapabilityProtocol() string { return "responses" }
func (openAIResponsesDriver) ProbePath(string) string    { return "responses" }

func (openAIResponsesDriver) BuildProbePayload(model string) map[string]any {
	return map[string]any{
		"model": model,
		"input": []any{
			map[string]any{"role": "developer", "content": "Reply in one word."},
			map[string]any{"role": "user", "content": "ping"},
		},
		"stream": true,
		"store":  false,
	}
}

func (openAIResponsesDriver) VerifyProbeBody(body io.Reader) bool {
	sc := bufio.NewScanner(io.LimitReader(body, 8<<20))
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	var lines []string
	flush := func() (stop, ok bool) {
		if len(lines) == 0 {
			return false, false
		}
		data := strings.Join(lines, "\n")
		lines = lines[:0]
		var event struct {
			Type string `json:"type"`
		}
		if json.Unmarshal([]byte(data), &event) != nil {
			return false, false
		}
		switch event.Type {
		case "response.completed":
			return true, true
		case "response.failed", "response.incomplete", "error":
			return true, false
		}
		return false, false
	}
	wholeObject := func() bool {
		return len(lines) > 0 && strings.HasSuffix(strings.TrimSpace(lines[len(lines)-1]), "}") &&
			json.Valid([]byte(strings.Join(lines, "\n")))
	}
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if stop, ok := flush(); stop {
				return ok
			}
			continue
		}
		data, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		if wholeObject() {
			if stop, completed := flush(); stop {
				return completed
			}
		}
		lines = append(lines, strings.TrimPrefix(data, " "))
	}
	_, ok := flush()
	return sc.Err() == nil && ok
}

func (openAIResponsesDriver) ParseModelsPage(raw []byte) ([]map[string]any, string, bool, bool) {
	return parseDataModelsPage(raw)
}
