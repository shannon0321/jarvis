// Package mcpsources brokers approved custom MCP sources in the manager.
package mcpsources

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/extension/mcprun"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/mcpclient"
	"github.com/shannon0321/jarvis/server/internal/pasteparse"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

const Key = "mcp_sources"

const (
	stdio          = "stdio"
	script         = "script"
	streamableHTTP = "streamable-http"
)

type definition struct {
	ID             string            `json:"id"`
	Transport      string            `json:"transport"`
	Command        []string          `json:"command,omitempty"`
	Script         string            `json:"script,omitempty"`
	ScriptSHA256   string            `json:"script_sha256,omitempty"`
	Args           []string          `json:"args,omitempty"`
	MachineID      string            `json:"machine_id,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
	SecretEnv      []string          `json:"secret_env,omitempty"`
	AllowedHosts   []string          `json:"allowed_hosts,omitempty"`
	URL            string            `json:"url,omitempty"`
	Headers        map[string]string `json:"headers,omitempty"`
	SecretHeaders  []string          `json:"secret_headers,omitempty"`
	ReadOnlyTools  []string          `json:"read_only_tools,omitempty"`
	Approval       string            `json:"approval,omitempty"`
	WorkComputers  bool              `json:"work_computers,omitempty"`
	TimeoutSec     int               `json:"timeout_sec,omitempty"`
	IdleTimeoutSec int               `json:"idle_timeout_sec,omitempty"`
	Meta           metadata          `json:"meta,omitzero"`
}

type metadata struct {
	Title   string `json:"title,omitempty"`
	Summary string `json:"summary,omitempty"`
	Author  string `json:"author,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

type document struct {
	Version int          `json:"version"`
	Sources []definition `json:"sources"`
}

var (
	sourceID       = lazyre.New(`^[a-z][a-z0-9]{0,15}$`)
	headerName     = lazyre.New(`^[A-Za-z0-9!#$%&'*+.^_|` + "\x60" + `~-]+$`)
	hostName       = lazyre.New(`^(\*\.)?[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)
	normalizedTool = lazyre.New(`[^a-z0-9]+`)
	reserved       = []string{"persona", "ext", "mcp", "task", "tasks", "todo", "todos", "agent", "agents", "a2a",
		"knowledge", "machine", "machines", "schedule", "decision", "decisions", "condition", "conditions", "report",
		"session", "secret", "secrets", "inbox", "ask", "interaction", "list", "computer", "browser", compat.MCPServer}
)

func decode(raw []byte, into any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if !json.Valid(raw) || d.Decode(into) != nil {
		// Decode errors can contain caller-provided field names.
		return i18n.Err("assistant-mcp_sources.invalid")
	}
	return nil
}

func (s *definition) check(connector func(string) bool) error {
	if !sourceID.MatchString(s.ID) || slices.Contains(reserved, s.ID) || connector(s.ID) {
		return i18n.Err("assistant-mcp_sources.source_id")
	}
	if s.Approval != "" && s.Approval != "ask" || s.TimeoutSec < 0 || s.TimeoutSec > 300 || s.IdleTimeoutSec < 0 || int64(s.IdleTimeoutSec) > math.MaxInt64/int64(time.Second) {
		return i18n.Err("assistant-mcp_sources.invalid")
	}
	if s.Transport != script && (s.Script != "" || s.ScriptSHA256 != "" || len(s.Args) > 0) ||
		strings.ContainsFunc(s.MachineID, unicode.IsControl) {
		return i18n.Err("assistant-mcp_sources.invalid")
	}
	switch s.Transport {
	case stdio, script:
		argv := s.Command
		if s.Transport == script {
			if len(s.Command) > 0 {
				return i18n.Err("assistant-mcp_sources.invalid")
			}
			argv = append([]string{s.Script}, s.Args...)
		}
		if len(argv) == 0 || !filepath.IsAbs(argv[0]) || s.URL != "" || len(s.Headers)+len(s.SecretHeaders) > 0 {
			return i18n.Err("assistant-mcp_sources.stdio")
		}
		for i, arg := range argv {
			option, value, assigned := strings.Cut(arg, "=")
			if strings.ContainsRune(arg, 0) || pasteparse.SecretValue(arg) || assigned && pasteparse.SecretEnv(strings.TrimLeft(option, "-"), value) ||
				i > 0 && strings.HasPrefix(arg, "-") && slices.ContainsFunc(pasteparse.NameWords(option), func(word string) bool { return slices.Contains(pasteparse.OptionWords, word) }) {
				return i18n.Err("assistant-mcp_sources.secret_args")
			}
		}
	case streamableHTTP:
		u, err := url.Parse(s.URL)
		if err != nil || u.User != nil || u.Hostname() == "" || u.Fragment != "" || (u.Scheme != "https" && u.Scheme != "http") ||
			len(s.Command)+len(s.Env)+len(s.SecretEnv)+len(s.AllowedHosts) > 0 || s.MachineID != "" {
			return i18n.Err("assistant-mcp_sources.http")
		}
		query, err := url.ParseQuery(u.RawQuery)
		if err != nil {
			return i18n.Err("assistant-mcp_sources.http")
		}
		for k, vals := range query {
			for _, v := range vals {
				if pasteparse.SecretHeader(k, v) {
					return i18n.Err("assistant-mcp_sources.secret_args")
				}
			}
		}
		for _, segment := range strings.Split(u.Path, "/") {
			if pasteparse.SecretValue(segment) {
				return i18n.Err("assistant-mcp_sources.secret_args")
			}
		}
	default:
		return i18n.Err("assistant-mcp_sources.invalid")
	}
	for _, h := range s.AllowedHosts {
		if !hostName.MatchString(h) || strings.Contains(h, "..") {
			return i18n.Err("assistant-mcp_sources.host")
		}
	}
	for _, v := range []string{s.Meta.Title, s.Meta.Summary, s.Meta.Author, s.Meta.Reason} {
		if pasteparse.SecretValue(v) {
			return i18n.Err("assistant-mcp_sources.secret_args")
		}
	}
	for _, name := range s.ReadOnlyTools {
		if name == "" || pasteparse.SecretValue(name) || strings.ContainsFunc(name, unicode.IsControl) {
			return i18n.Err("assistant-mcp_sources.invalid")
		}
	}
	if err := checkFields(s.Env, s.SecretEnv, validEnv, pasteparse.SecretEnv); err != nil {
		return err
	}
	if err := checkFields(s.Headers, s.SecretHeaders, validHeader, pasteparse.SecretHeader); err != nil {
		return err
	}
	s.SecretEnv, s.SecretHeaders = sorted(s.SecretEnv), sorted(s.SecretHeaders)
	s.AllowedHosts, s.ReadOnlyTools = sorted(s.AllowedHosts), sorted(s.ReadOnlyTools)
	s.Approval = "ask"
	if s.TimeoutSec == 0 {
		s.TimeoutSec = 30
	}
	if s.IdleTimeoutSec == 0 {
		s.IdleTimeoutSec = 300
	}
	return nil
}

func checkFields(plain map[string]string, secret []string, valid func(string) bool, isSecret func(string, string) bool) error {
	names := map[string]bool{}
	for k, v := range plain {
		if isSecret(k, v) || strings.Contains(v, "op://") {
			return i18n.Err("assistant-mcp_sources.secret_args")
		}
		if !valid(k) || strings.ContainsFunc(v, unicode.IsControl) || names[strings.ToLower(k)] {
			return i18n.Err("assistant-mcp_sources.invalid")
		}
		names[strings.ToLower(k)] = true
	}
	for _, k := range secret {
		if !valid(k) || names[strings.ToLower(k)] {
			return i18n.Err("assistant-mcp_sources.invalid")
		}
		names[strings.ToLower(k)] = true
	}
	return nil
}

func validEnv(k string) bool {
	return mcprun.ValidEnv(k)
}

func validHeader(k string) bool {
	lower := strings.ToLower(k)
	return headerName.MatchString(k) && !strings.HasPrefix(lower, "mcp-") &&
		!slices.Contains([]string{"host", "accept", "content-type", "content-length", "transfer-encoding", "connection",
			"upgrade", "proxy-authorization", "idempotency-key", "x-idempotency-key"}, lower)
}

func sorted(v []string) []string {
	slices.Sort(v)
	return slices.Compact(v)
}

func wireName(source, raw string) (string, error) {
	normalized := strings.Trim(normalizedTool.ReplaceAllString(strings.ToLower(raw), "_"), "_")
	if normalized == "" {
		return "", errors.New("MCP tool name is empty after normalization")
	}
	name := source + "_" + normalized
	if len(name) > 50 {
		sum := sha256.Sum256([]byte(source + ":" + raw))
		name = fmt.Sprintf("%s_%x", strings.TrimRight(name[:43], "_"), sum[:3])
	}
	return name, nil
}

type declaredTool struct {
	proto.Tool
	Raw string `json:"raw"`
}

func catalog(source string, list []mcpclient.Tool, redact redactor) ([]declaredTool, error) {
	seen := map[string]bool{}
	tools := make([]declaredTool, 0, len(list))
	for _, t := range list {
		name, err := wireName(source, t.Name)
		if err != nil || seen[name] || redact.text(t.Name) != t.Name {
			return nil, i18n.Err("assistant-mcp_sources.collision")
		}
		seen[name] = true
		schema, err := redact.json(t.InputSchema, false)
		if err != nil || len(schema) > 16<<10 {
			return nil, i18n.Err("assistant-mcp_sources.schema")
		}
		if _, err := mcpclient.CompileSchema(schema); err != nil {
			return nil, i18n.Err("assistant-mcp_sources.schema")
		}
		tools = append(tools, declaredTool{Tool: proto.Tool{Name: name, Description: textfmt.ClipBytes(redact.text(t.Description), 4096), InputSchema: schema}, Raw: t.Name})
	}
	slices.SortFunc(tools, func(a, b declaredTool) int { return strings.Compare(a.Name, b.Name) })
	return tools, nil
}
