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

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/builtinmcp"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/extension"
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
	builtin        = "builtin"
)

type definition struct {
	ID             string            `json:"id"`
	Transport      string            `json:"transport"`
	Command        []string          `json:"command,omitempty"`
	Script         string            `json:"script,omitempty"`
	ScriptSHA256   string            `json:"script_sha256,omitempty"`
	Args           []string          `json:"args,omitempty"`
	MachineID      string            `json:"machine_id,omitempty"`
	Machines       []string          `json:"machines,omitempty"`
	MachineScope   string            `json:"machine_scope,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
	SecretEnv      []string          `json:"secret_env,omitempty"`
	AllowedHosts   []string          `json:"allowed_hosts,omitempty"`
	URL            string            `json:"url,omitempty"`
	Headers        map[string]string `json:"headers,omitempty"`
	SecretHeaders  []string          `json:"secret_headers,omitempty"`
	SecretRefs     map[string]string `json:"secret_refs,omitempty"`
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
	// Source IDs become tool prefixes. Reserve the built-in computer and browser namespaces.
	reserved = []string{"persona", "ext", "mcp", "task", "tasks", "todo", "todos", "agent", "agents", "a2a",
		"knowledge", "machine", "machines", "schedule", "decision", "decisions", "condition", "conditions", "report",
		"session", "secret", "secrets", "inbox", "ask", "interaction", "list", "computer", "browser", compat.MCPServer}
)

func decode(raw []byte, into any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if !json.Valid(raw) {
		return invalidField("$", "invalid")
	}
	if err := d.Decode(into); err != nil {
		// Unknown field names are input, so only report paths from the decoder's typed fields.
		var mismatch *json.UnmarshalTypeError
		if errors.As(err, &mismatch) && mismatch.Field != "" {
			return invalidField("$."+mismatch.Field, "invalid")
		}
		return invalidField("$", "invalid")
	}
	return nil
}

type fieldError struct {
	path string
	error
}

func (e fieldError) ValidationIssues() []assistantwire.ValidationIssue {
	return []assistantwire.ValidationIssue{{Path: e.path, Issue: i18n.English(e.error)}}
}

func (e fieldError) Unwrap() error { return e.error }

func invalidField(path, code string) error {
	return fieldError{path, i18n.Err("assistant-mcp_sources." + code)}
}

func (s definition) placement() assistantwire.MCPSourceMachines {
	placement := assistantwire.MCPSourceMachines{MachineID: s.MachineID, Machines: s.Machines, MachineScope: s.MachineScope}
	if s.isAndroid() {
		placement.MachineScope = assistantwire.MCPSourceMachine
	}
	return placement
}

func (s definition) isAndroid() bool { return s.ID == builtinmcp.Android && s.Transport == builtin }

func (s definition) targets() []definition {
	ids := s.placement().IDs()
	if len(ids) == 0 {
		return []definition{s}
	}
	targets := make([]definition, 0, len(ids))
	for _, id := range ids {
		s.MachineID = id
		targets = append(targets, s)
	}
	return targets
}

func (s *definition) check(connector func(string) bool) error {
	if !sourceID.MatchString(s.ID) || slices.Contains(reserved, s.ID) || connector(s.ID) {
		return invalidField("$.id", "source_id")
	}
	if s.Approval != "" && s.Approval != "ask" {
		return invalidField("$.approval", "invalid")
	}
	if s.TimeoutSec < 0 || s.TimeoutSec > 300 {
		return invalidField("$.timeout_sec", "invalid")
	}
	if s.IdleTimeoutSec < 0 || int64(s.IdleTimeoutSec) > math.MaxInt64/int64(time.Second) {
		return invalidField("$.idle_timeout_sec", "invalid")
	}
	if s.Transport != script && (s.Script != "" || s.ScriptSHA256 != "" || len(s.Args) > 0) ||
		strings.ContainsFunc(s.MachineID, unicode.IsControl) {
		return i18n.Err("assistant-mcp_sources.invalid")
	}
	bound := s.MachineID != "" || len(s.Machines) > 0
	switch s.placement().Scope() {
	case assistantwire.MCPSourceAll:
		if len(s.Machines) > 0 {
			return invalidField("$.machine_scope", "invalid")
		}
	case assistantwire.MCPSourceMachine:
		if !bound {
			return invalidField("$.machines", "invalid")
		}
	default:
		return invalidField("$.machine_scope", "invalid")
	}
	for _, id := range s.Machines {
		if id == "" || strings.ContainsFunc(id, unicode.IsControl) {
			return invalidField("$.machines", "invalid")
		}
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
		u, err := mcpclient.ParseHTTPEndpoint(s.URL, bound)
		if err != nil || len(s.Command)+len(s.Env)+len(s.SecretEnv)+len(s.AllowedHosts) > 0 {
			return invalidField("$.url", "http")
		}
		query, err := url.ParseQuery(u.RawQuery)
		if err != nil {
			return invalidField("$.url", "http")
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
		return invalidField("$.transport", "invalid")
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
		if name == "" || pasteparse.SecretValue(name) || strings.ContainsAny(name, "*?[]") ||
			strings.ContainsFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) {
			return invalidField("$.read_only_tools", "invalid")
		}
	}
	envRefs, headerRefs := s.references()
	if err := checkFields(s.Env, s.SecretEnv, envRefs, validEnv, pasteparse.SecretEnv); err != nil {
		return err
	}
	if err := checkFields(s.Headers, s.SecretHeaders, headerRefs, validHeader, pasteparse.SecretHeader); err != nil {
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

func (s definition) references() (env, headers map[string]string) {
	if s.Transport == streamableHTTP {
		return nil, s.SecretRefs
	}
	return s.SecretRefs, nil
}

func (s definition) passwordlessLoopback() bool {
	if s.Transport != streamableHTTP || s.MachineID == "" || len(s.Machines) != 0 || s.WorkComputers || s.Approval != "ask" ||
		len(s.SecretEnv)+len(s.SecretHeaders)+len(s.SecretRefs)+len(s.Headers) != 0 {
		return false
	}
	u, err := mcpclient.ParseHTTPEndpoint(s.URL, true)
	return err == nil && u.Scheme == "http" && u.RawQuery == ""
}

func checkFields(plain map[string]string, secret []string, refs map[string]string, valid func(string) bool, isSecret func(string, string) bool) error {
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
	for k, ref := range refs {
		scheme, _ := extension.ReferenceScheme(ref)
		path := strings.Split(strings.TrimPrefix(ref, "op://"), "/")
		if !valid(k) || names[strings.ToLower(k)] || scheme != "op" || len(path) < 3 || slices.Contains(path, "") {
			return invalidField("$.secret_refs", "invalid")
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
	Raw          string `json:"raw"`
	ReadOnlyHint *bool  `json:"read_only_hint,omitempty"`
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
		tool := declaredTool{Tool: proto.Tool{Name: name, Description: textfmt.ClipBytes(redact.text(t.Description), 4096), InputSchema: schema}, Raw: t.Name}
		if t.Annotations != nil {
			tool.ReadOnlyHint = t.Annotations.ReadOnlyHint
		}
		tools = append(tools, tool)
	}
	slices.SortFunc(tools, func(a, b declaredTool) int { return strings.Compare(a.Name, b.Name) })
	return tools, nil
}
