package mcpsources

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/extension"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/mcpclient"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type localSchemas struct{}

func (localSchemas) Load(string) (any, error) {
	return nil, errors.New("external MCP schema references are disabled")
}

func compileSchema(raw json.RawMessage) (*jsonschema.Schema, error) {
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

func validate(schema, args json.RawMessage) error {
	compiled, err := compileSchema(schema)
	if err != nil {
		return i18n.Err("assistant-mcp_sources.schema")
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(args))
	if _, ok := doc.(map[string]any); err != nil || !ok || compiled.Validate(doc) != nil {
		// Validation errors may quote submitted arguments or schema values.
		return i18n.Err("assistant-mcp_sources.stale_schema")
	}
	return nil
}

type redactor struct {
	secrets []string
	replace *strings.Replacer
}

func newRedactor(values ...map[string]string) redactor {
	var patterns []string
	for _, group := range values {
		for _, secret := range group {
			if secret != "" {
				patterns = append(patterns, secret, url.QueryEscape(secret), base64.StdEncoding.EncodeToString([]byte(secret)))
				if token, ok := strings.CutPrefix(secret, "Bearer "); ok && token != "" {
					patterns = append(patterns, token)
				}
			}
		}
	}
	patterns = sorted(patterns)
	slices.SortStableFunc(patterns, func(a, b string) int { return len(b) - len(a) })
	var replacements []string
	for _, pattern := range patterns {
		replacements = append(replacements, pattern, "[redacted]")
	}
	return redactor{secrets: patterns, replace: strings.NewReplacer(replacements...)}
}

func (r redactor) text(s string) string { return r.replace.Replace(s) }

func (r redactor) json(raw json.RawMessage, stripReserved bool) (json.RawMessage, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	return json.Marshal(r.value(v, stripReserved))
}

func (r redactor) value(v any, stripReserved bool) any {
	switch v := v.(type) {
	case string:
		return r.text(v)
	case map[string]any:
		m := make(map[string]any, len(v))
		for k, x := range v {
			if !stripReserved || !strings.HasPrefix(k, "persona_") {
				m[r.text(k)] = r.value(x, stripReserved)
			}
		}
		return m
	case []any:
		for i, x := range v {
			v[i] = r.value(x, stripReserved)
		}
	}
	return v
}

func (r redactor) result(upstream mcpclient.ToolResult) (proto.ToolResult, error) {
	structured, err := r.json(upstream.StructuredContent, true)
	if err != nil {
		return proto.ToolResult{}, i18n.Err("assistant-mcp_sources.result")
	}
	out := proto.ToolResult{IsError: upstream.IsError, StructuredContent: structured}
	textBytes := len(structured)
	for _, raw := range upstream.Content {
		var c struct {
			Type     string
			Text     string
			Data     string
			MimeType string
		}
		if err := json.Unmarshal(raw, &c); err != nil {
			return proto.ToolResult{}, i18n.Err("assistant-mcp_sources.result")
		}
		switch c.Type {
		case "text":
			text := r.text(c.Text)
			textBytes += len(text)
			out.Content = append(out.Content, proto.Content{Type: "text", Text: text})
		case "image":
			image, err := base64.StdEncoding.DecodeString(c.Data)
			if err == nil && !slices.ContainsFunc(r.secrets, func(s string) bool { return bytes.Contains(image, []byte(s)) || strings.Contains(c.Data, s) }) {
				mime := r.text(c.MimeType)
				textBytes += len(mime)
				out.Content = append(out.Content, proto.Content{Type: "image", Data: c.Data, MimeType: mime})
			}
		case "resource_link":
			safe, err := r.json(raw, true)
			if err != nil {
				return proto.ToolResult{}, i18n.Err("assistant-mcp_sources.result")
			}
			textBytes += len(safe)
			out.Content = append(out.Content, proto.Content{Type: "text", Text: string(safe)})
		}
		if textBytes > 1<<20 {
			return proto.ToolResult{}, i18n.Err("assistant-mcp_sources.result")
		}
	}
	if textBytes > 1<<20 {
		return proto.ToolResult{}, i18n.Err("assistant-mcp_sources.result")
	}
	return out, nil
}

func (d *Domain) grant(ctx context.Context, id string, names []string, sealed string) (map[string]string, error) {
	stored, err := d.open(sealed)
	if err != nil {
		return nil, err
	}
	values := make(map[string]string, len(names))
	for _, name := range names {
		value := stored[name]
		if ref, ok := extension.ReferenceOf(value); ok {
			value, err = d.deps.Resolve(ctx, ref, id)
			if err != nil {
				return nil, i18n.Err("assistant-mcp_sources.secret_resolve")
			}
		}
		if value == "" || strings.ContainsRune(value, 0) {
			return nil, i18n.Err("assistant-mcp_sources.secret_missing")
		}
		values[name] = value
	}
	return values, nil
}

func (d *Domain) open(sealed string) (map[string]string, error) {
	if sealed == "" {
		return nil, nil
	}
	value, err := d.deps.Open(sealed)
	var values map[string]string
	if err != nil || json.Unmarshal([]byte(value), &values) != nil {
		return nil, i18n.Err("assistant-mcp_sources.secret_resolve")
	}
	return values, nil
}

func (d *Domain) seal(names []string, id, field, old string, answers map[string]string) (string, error) {
	if len(names) == 0 {
		return "", nil
	}
	stored, err := d.open(old)
	if err != nil {
		return "", err
	}
	values := make(map[string]string, len(names))
	for _, name := range names {
		v := answers[fieldKey(id, field, name)]
		if strings.ContainsRune(v, 0) {
			return "", i18n.Err("assistant-mcp_sources.secret_missing")
		}
		if v == "" {
			v = stored[name]
		} else if strings.HasPrefix(v, "op://") {
			if _, ok := extension.ReferenceScheme(v); !ok {
				return "", i18n.Err("assistant-mcp_sources.secret_missing")
			}
			v = extension.SealedReference(v)
		}
		if v == "" {
			return "", i18n.Err("assistant-mcp_sources.secret_missing")
		}
		values[name] = v
	}
	return d.deps.Seal(jsonString(values))
}

func sourceFrom(b db.ExtensionBrick) (definition, error) {
	var def definition
	if b.Body != "" {
		if err := decode([]byte(b.Body), &def); err != nil {
			return def, err
		}
	}
	return def, nil
}

func jsonString(v any) string {
	body, _ := json.Marshal(v)
	return string(body)
}
