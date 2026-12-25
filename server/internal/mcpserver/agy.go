package mcpserver

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"github.com/shannon0321/jarvis/server/internal/toolpriority"
	"io"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/prompts"
)

type agyGatewayKey struct{}

// ServeAgy applies the Antigravity declaration budget and reloads the scoped
// ticket on each request so the same gateway can survive a node reload.
func ServeAgy(ctx context.Context, version string, in io.Reader, out io.Writer, readTicket func() (string, error)) error {
	return Serve(context.WithValue(ctx, agyGatewayKey{}, readTicket), version, in, out)
}

// agyDeclarations are the declarations Antigravity gets of tools, within toolpriority.AgyDeclareBytes, and whether
// the persona_call gateway is among them. When they do not all fit, every tool starts behind the gateway, whose
// description names it. Taken in the order of agyPriority, a tool is declared when its bytes, less the name the gateway
// no longer carries, still fit, with its description cut to the first paragraph where only that fits. The list so fits
// after every step and nothing declared is taken back; what did not fit gets another turn once later names are gone.
func agyDeclarations(tools []declaration, requireGateway bool) ([]declaration, bool) {
	waiting := make([]declaration, len(tools))
	used := 1 // the opening bracket; agyWeight has the comma or bracket after each tool
	for i, tool := range tools {
		waiting[i] = agyDeclaration(tool)
		used += agyWeight(waiting[i])
	}
	if !requireGateway && used <= toolpriority.AgyDeclareBytes {
		return waiting, false
	}
	if gateway := agyGateway(nil); used+agyWeight(gateway) <= toolpriority.AgyDeclareBytes {
		return append(waiting, gateway), true
	}
	slices.SortStableFunc(waiting, func(a, b declaration) int { return cmp.Compare(agyPriority(a.Name), agyPriority(b.Name)) })
	used = 1
	out := make([]declaration, 0, len(tools)+1)
	for {
		var left []declaration
		for i, tool := range waiting {
			room := toolpriority.AgyDeclareBytes - used - agyWeight(agyGateway(slices.Concat(left, waiting[i+1:])))
			if agyWeight(tool) > room {
				short := agyCompact(tool)
				if agyWeight(short) > room {
					left = append(left, tool)
					continue
				}
				tool = short
			}
			used += agyWeight(tool)
			out = append(out, tool)
		}
		if len(left) == len(waiting) {
			return append(out, agyGateway(left)), true
		}
		waiting = left
	}
}

// agyPriority reserves the knowledge and core task tools, then the essential ones, then the Manager's ranked ones.
func agyPriority(name string) int {
	switch {
	case prompts.KnowledgeEager(name):
		return -1
	case toolpriority.CoreTask(name):
		return 0
	case toolpriority.Direct(name):
		return 1
	case toolpriority.Rank(name) > 0:
		return 2
	}
	return 3
}

// agyGateway is Antigravity's declaration of persona_call, naming the tools deferred behind it for lack of room.
func agyGateway(deferred []declaration) declaration {
	gateway := agyDeclaration(progressiveDeclaration())
	if len(deferred) > 0 {
		names := make([]string, len(deferred))
		for i, tool := range deferred {
			names[i] = tool.Name
		}
		gateway.Description = prompts.RenderAgyDeferred(prompts.AgyDeferred{Description: gateway.Description, Names: names})
	}
	return gateway
}

// agyWeight is what a declaration takes in the list: its JSON and the comma or bracket after it.
func agyWeight(tool declaration) int {
	return toolpriority.AgyDeclaredSize(tool.Name, tool.Description, tool.InputSchema) + 1
}

// agyCompact cuts a tool's description to its first paragraph, saying where the whole one is.
func agyCompact(tool declaration) declaration {
	first, _, _ := strings.Cut(tool.Description, "\n\n")
	if chars := []rune(first); len(chars) > 1200 {
		first = string(chars[:1200])
	}
	tool.Description = prompts.RenderAgyCompactTool(prompts.AgyCompactTool{Name: tool.Name, Description: first})
	return tool
}

func agyDeclaration(tool declaration) declaration {
	result := tool.definition()
	// The budget already bounds this list. Give AGY each selected schema
	// directly so it never offers these tools through call_mcp_tool.
	result.Meta = map[string]bool{agyAlwaysLoad: true}
	body, ok := tool.InputSchema.(json.RawMessage)
	if !ok {
		return result
	}
	var schema any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if decoder.Decode(&schema) == nil {
		projectAgySchema(schema)
		result.InputSchema = schema
	}
	return result
}

func projectAgySchema(value any) {
	schema, ok := value.(map[string]any)
	if !ok {
		if list, ok := value.([]any); ok {
			for _, item := range list {
				projectAgySchema(item)
			}
		}
		return
	}
	if enum, exists := schema["enum"]; exists {
		values, ok := enum.([]any)
		if !ok || len(values) == 0 || slices.ContainsFunc(values, func(value any) bool {
			text, ok := value.(string)
			return !ok || text == ""
		}) {
			delete(schema, "enum")
		}
	}
	for _, key := range []string{"properties", "patternProperties", "$defs", "definitions", "dependentSchemas", "dependencies"} {
		if children, ok := schema[key].(map[string]any); ok {
			for _, child := range children {
				projectAgySchema(child)
			}
		}
	}
	for _, key := range []string{
		"additionalProperties", "additionalItems", "contains", "propertyNames", "not", "if", "then", "else",
		"unevaluatedProperties", "unevaluatedItems", "contentSchema", "allOf", "anyOf", "oneOf", "prefixItems", "items",
	} {
		if child, exists := schema[key]; exists {
			projectAgySchema(child)
		}
	}
}
