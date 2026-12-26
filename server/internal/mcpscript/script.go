// Package mcpscript serves ordinary MCP over stdio from a small script protocol.
package mcpscript

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/mcpclient"
	"github.com/shannon0321/jarvis/server/internal/redact"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

const (
	Command     = "mcp-script"
	Usage       = "  personad mcp-script [--expect-sha256 <hex>] [--check | --describe] -- /abs/path/to/script [args...]"
	maxScript   = 1 << 20
	maxDescribe = 256 << 10
	maxStderr   = 4096
	pathEnv     = "PATH=/usr/local/bin:/usr/bin:/bin"
	// EnvNames is set by the sandbox launcher, with names only.
	EnvNames = "PERSONA_MCP_SCRIPT_ENV"
)

var (
	ErrModified = errors.New("script modified since approval; re-approve via persona_settings")
	toolName    = lazyre.New(`^[A-Za-z0-9_.-]{1,128}$`)
)

type Inspection struct {
	Path    string `json:"path"`
	SHA256  string `json:"sha256"`
	Preview string `json:"preview"`
}

type script struct {
	program string
	option  []string
	bytes   []byte
}

func Verify(path, expected string) error {
	if expected == "" {
		return ErrModified
	}
	_, _, err := readScript(path, expected)
	return err
}

func Inspect(path string) (Inspection, error) {
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return Inspection{}, err
	}
	s, digest, err := readScript(canonical, "")
	if err != nil {
		return Inspection{}, err
	}
	const lineLimit, byteLimit = 40, 4096
	lines := strings.SplitN(string(s.bytes), "\n", lineLimit+1)
	preview := redact.Text(strings.Join(lines[:min(lineLimit, len(lines))], "\n"), "[redacted]")
	if len(lines) > lineLimit && lines[lineLimit] != "" {
		preview += "\n…"
	}
	if len(preview) > byteLimit {
		preview = strings.TrimSuffix(textfmt.ClipBytes(preview, byteLimit-1), "…") + "\n…"
	}
	return Inspection{canonical, digest, preview}, nil
}

func readScript(path, expected string) (script, string, error) {
	if !filepath.IsAbs(path) {
		return script{}, "", errors.New("script path must be absolute")
	}
	f, err := openScript(path)
	if err != nil {
		return script{}, "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return script{}, "", err
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0111 == 0 {
		return script{}, "", errors.New("script must be an executable regular file")
	}
	source, err := io.ReadAll(io.LimitReader(f, maxScript+1))
	if err != nil {
		return script{}, "", err
	}
	if len(source) > maxScript {
		return script{}, "", errors.New("script exceeds 1 MiB")
	}
	sum := sha256.Sum256(source)
	digest := hex.EncodeToString(sum[:])
	if expected != "" && !strings.EqualFold(digest, expected) {
		return script{}, "", ErrModified
	}
	line, _, _ := bytes.Cut(source, []byte("\n"))
	interpreter, ok := strings.CutPrefix(string(line), "#!")
	if !ok {
		return script{}, "", errors.New("script requires a shebang")
	}
	interpreter = strings.Trim(interpreter, " \t")
	var option []string
	if split := strings.IndexAny(interpreter, " \t"); split >= 0 {
		option = []string{strings.TrimLeft(interpreter[split:], " \t")}
		interpreter = interpreter[:split]
	}
	if !filepath.IsAbs(interpreter) || strings.ContainsAny(string(line), "\x00\r") {
		return script{}, "", errors.New("script requires an absolute shebang interpreter")
	}
	return script{interpreter, option, source}, digest, nil
}

type execute func(context.Context, string, json.RawMessage, int) (stdout, stderr []byte, err error)

func Run(ctx context.Context, args []string, in io.ReadCloser, out, stderr io.Writer) error {
	return runCLI(ctx, args, in, out, stderr, script.run)
}

func runCLI(ctx context.Context, args []string, in io.ReadCloser, out, stderr io.Writer,
	start func(script, context.Context, []string, []byte, int) ([]byte, []byte, error)) error {
	options := flag.NewFlagSet("mcp-script", flag.ContinueOnError)
	options.SetOutput(stderr)
	check := options.Bool("check", false, "validate the script's declared tools")
	display := options.Bool("describe", false, "print the script's declared tools")
	var digest string
	options.Func("expect-sha256", "require the approved script digest", func(value string) error {
		if _, err := hex.DecodeString(value); err != nil || len(value) != sha256.Size*2 {
			return errors.New("expected SHA-256 must be 64 hexadecimal characters")
		}
		digest = value
		return nil
	})
	if err := options.Parse(args); err != nil {
		return err
	}
	if options.NArg() == 0 || *check && *display {
		return errors.New(Usage)
	}
	run := func(ctx context.Context, op string, arguments json.RawMessage, limit int) ([]byte, []byte, error) {
		s, _, err := readScript(options.Arg(0), digest)
		if err != nil {
			return nil, nil, err
		}
		return start(s, ctx, slices.Concat([]string{op}, options.Args()[1:]), arguments, limit)
	}
	tools, err := describe(ctx, run)
	if err != nil {
		return err
	}
	if *check {
		_, err := fmt.Fprintln(out, "ok")
		return err
	}
	if *display {
		return json.NewEncoder(out).Encode(map[string]any{"tools": tools})
	}
	return serve(ctx, in, out, tools, run)
}

func describe(ctx context.Context, run execute) ([]mcpclient.Tool, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, _, err := run(ctx, "--describe", nil, maxDescribe)
	if err != nil {
		return nil, fmt.Errorf("script discovery: %w", err)
	}
	var catalog struct {
		Tools []mcpclient.Tool `json:"tools"`
	}
	if json.Unmarshal(out, &catalog) != nil || catalog.Tools == nil || len(catalog.Tools) > 200 {
		return nil, errors.New("invalid script tool catalog")
	}
	names := make(map[string]bool, len(catalog.Tools))
	for _, tool := range catalog.Tools {
		if !toolName.MatchString(tool.Name) || strings.HasPrefix(tool.Name, "-") || names[tool.Name] {
			return nil, errors.New("invalid or duplicate script tool name")
		}
		names[tool.Name] = true
		var schema struct {
			Type string `json:"type"`
		}
		if len(tool.InputSchema) > 16<<10 || json.Unmarshal(tool.InputSchema, &schema) != nil || schema.Type != "object" {
			return nil, errors.New("script tool inputSchema must be an object schema of at most 16 KiB")
		}
		if _, err := mcpclient.CompileSchema(tool.InputSchema); err != nil {
			return nil, errors.New("invalid script tool inputSchema")
		}
	}
	return catalog.Tools, nil
}

func childEnv() []string {
	env := []string{pathEnv}
	if names, ok := os.LookupEnv(EnvNames); ok {
		for _, name := range strings.Fields(names) {
			if value, ok := os.LookupEnv(name); ok {
				env = append(env, name+"="+value)
			}
		}
	}
	return env
}
