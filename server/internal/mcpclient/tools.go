package mcpclient

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const (
	maxTools            = 200
	maxCatalogPages     = maxTools
	maxDescriptionBytes = 4096
	maxSchemaBytes      = 16 << 10
	maxTextBytes        = 1 << 20
	maxImageBytes       = 8 << 20

	// Truncating a JSON Schema can change validation. Use a valid schema that
	// rejects every argument object when the source schema exceeds the limit.
	oversizedSchema = `{"type":"object","not":{}}`
)

// Tool describes one tool exposed by the upstream server.
type Tool struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	InputSchema json.RawMessage  `json:"inputSchema"`
	Annotations *ToolAnnotations `json:"annotations,omitempty"`
}

// ToolAnnotations carries upstream hints. These do not authorize any operation.
type ToolAnnotations struct {
	ReadOnlyHint *bool `json:"readOnlyHint,omitempty"`
}

// ToolResult preserves MCP content blocks and structured output after size validation.
type ToolResult struct {
	Content           []json.RawMessage `json:"content"`
	StructuredContent json.RawMessage   `json:"structuredContent,omitempty"`
	IsError           bool              `json:"isError"`
}

// ListTools returns a complete catalog within the tool and page limits.
// An oversized or incomplete catalog returns an error and no partial inventory.
func (c *Client) ListTools(ctx context.Context) ([]Tool, error) {
	s, err := c.toolSession()
	if err != nil {
		return nil, err
	}
	var tools []Tool
	var params struct {
		Cursor string `json:"cursor,omitempty"`
	}
	for range maxCatalogPages {
		reply, err := c.request(ctx, s, "tools/list", params, nil)
		if err != nil {
			return nil, err
		}
		var page struct {
			Tools      json.RawMessage `json:"tools"`
			NextCursor string          `json:"nextCursor"`
		}
		if err := decodeObject(reply.message.Result, &page); err != nil {
			return nil, err
		}
		tools, err = appendTools(tools, page.Tools)
		if err != nil {
			return nil, err
		}
		if page.NextCursor == "" {
			return tools, nil
		}
		if page.NextCursor == params.Cursor {
			return nil, fmt.Errorf("%w: tools cursor did not advance", ErrProtocol)
		}
		params.Cursor = page.NextCursor
	}
	return nil, fmt.Errorf("%w: tools catalog pages", ErrLimit)
}

func appendTools(tools []Tool, payload json.RawMessage) ([]Tool, error) {
	d := json.NewDecoder(bytes.NewReader(payload))
	if token, err := d.Token(); err != nil || token != json.Delim('[') {
		return nil, ErrProtocol
	}
	for d.More() {
		if len(tools) == maxTools {
			return nil, fmt.Errorf("%w: tools catalog entries", ErrLimit)
		}
		var tool Tool
		if err := d.Decode(&tool); err != nil || tool.Name == "" || len(tool.InputSchema) == 0 || tool.InputSchema[0] != '{' {
			return nil, ErrProtocol
		}
		tool.Description = clipDescription(tool.Description)
		if len(tool.InputSchema) > maxSchemaBytes {
			tool.InputSchema = json.RawMessage(oversizedSchema)
		}
		tools = append(tools, tool)
	}
	return tools, nil
}

func clipDescription(s string) string {
	if len(s) <= maxDescriptionBytes {
		return s
	}
	end := maxDescriptionBytes
	for !utf8.RuneStart(s[end]) {
		end--
	}
	return strings.Clone(s[:end])
}

// CallTool issues one call and observes the caller's cancellation and deadline.
// Progress runs synchronously on the calling goroutine. It must return promptly.
func (c *Client) CallTool(ctx context.Context, name string, arguments json.RawMessage, progress func(Progress)) (ToolResult, error) {
	s, err := c.toolSession()
	if err != nil {
		return ToolResult{}, err
	}
	id := c.sequence.Add(1)
	params := struct {
		Name      string            `json:"name"`
		Arguments json.RawMessage   `json:"arguments,omitempty"`
		Meta      map[string]uint64 `json:"_meta,omitempty"`
	}{Name: name, Arguments: arguments}
	if progress != nil {
		params.Meta = map[string]uint64{"progressToken": id}
	}
	reply, err := c.call(ctx, s, id, "tools/call", params, progress)
	if err != nil {
		return ToolResult{}, err
	}
	result, err := decodeToolResult(reply.message.Result)
	if err != nil {
		return ToolResult{}, errors.Join(ErrAmbiguousOutcome, err)
	}
	return result, nil
}

func decodeToolResult(data json.RawMessage) (ToolResult, error) {
	var result ToolResult
	if err := decodeObject(data, &result); err != nil {
		return ToolResult{}, err
	}
	if result.Content == nil && result.StructuredContent == nil {
		return ToolResult{}, ErrProtocol
	}
	textBytes, imageBytes := len(result.StructuredContent), 0
	for _, raw := range result.Content {
		fields, err := contentFields(raw)
		if err != nil {
			return ToolResult{}, err
		}
		kind, err := contentString(fields["type"])
		if err != nil {
			return ToolResult{}, ErrProtocol
		}
		switch kind {
		case "text":
			delete(fields, "type")
			value, err := contentString(fields["text"])
			if err != nil {
				return ToolResult{}, ErrProtocol
			}
			textBytes += len(value)
			delete(fields, "text")
		case "image":
			delete(fields, "type")
			value, err := contentString(fields["data"])
			if err != nil {
				return ToolResult{}, ErrProtocol
			}
			left := maxImageBytes - imageBytes
			decoder := base64.NewDecoder(base64.StdEncoding, strings.NewReader(value))
			size, err := io.Copy(io.Discard, io.LimitReader(decoder, int64(left)+1))
			if size > int64(left) {
				return ToolResult{}, fmt.Errorf("%w: tool result images", ErrLimit)
			}
			if err != nil {
				return ToolResult{}, ErrProtocol
			}
			imageBytes += int(size)
			delete(fields, "data")
		}
		for field, value := range fields {
			textBytes += len(field) + len(value)
		}
		if textBytes > maxTextBytes {
			return ToolResult{}, fmt.Errorf("%w: tool result text", ErrLimit)
		}
	}
	if textBytes > maxTextBytes {
		return ToolResult{}, fmt.Errorf("%w: tool result text", ErrLimit)
	}
	return result, nil
}

func contentString(raw json.RawMessage) (string, error) {
	var value *string
	if json.Unmarshal(raw, &value) != nil || value == nil {
		return "", ErrProtocol
	}
	return *value, nil
}

func contentFields(raw json.RawMessage) (map[string]json.RawMessage, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	if token, err := d.Token(); err != nil || token != json.Delim('{') {
		return nil, ErrProtocol
	}
	fields := make(map[string]json.RawMessage)
	for d.More() {
		key, err := d.Token()
		name, ok := key.(string)
		if err != nil || !ok {
			return nil, ErrProtocol
		}
		// The raw block is forwarded, so a duplicate field would let different
		// decoders use different payloads from the one size-checked here.
		if _, exists := fields[name]; exists {
			return nil, ErrProtocol
		}
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			return nil, ErrProtocol
		}
		fields[name] = value
	}
	return fields, nil
}

type localSchemas struct{}

func (localSchemas) Load(string) (any, error) {
	return nil, errors.New("external MCP schema references are disabled")
}

// CompileSchema compiles an MCP schema without fetching external references.
func CompileSchema(raw json.RawMessage) (*jsonschema.Schema, error) {
	data, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	const name = "https://example.com/mcp-tool-schema"
	c := jsonschema.NewCompiler()
	c.UseLoader(localSchemas{})
	if err := c.AddResource(name, data); err != nil {
		return nil, err
	}
	return c.Compile(name)
}
