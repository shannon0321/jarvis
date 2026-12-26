package eval

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/osproc"
)

const maxResponse = 64 << 10

// Process runs owner-authorized hook commands with a small, explicitly selected environment.
type Process struct {
	Path string
	// Dir is the folder a command runs in, the session's when nil: who judges other computers' calls has no such folder.
	Dir func(context.Context, hookwire.Invocation) string
}

func (p Process) RunCommand(ctx context.Context, h hookwire.HandlerConfig, in hookwire.Invocation) (CommandResult, error) {
	if len(h.Command) == 0 {
		return CommandResult{}, errors.New("hook command is empty")
	}
	cwd := in.Session.Cwd
	if p.Dir != nil {
		cwd = p.Dir(ctx, in)
	}
	bin, err := hookExecutable(h.Command[0], cwd, p.Path)
	if err != nil {
		return CommandResult{}, err
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return CommandResult{}, err
	}
	cmd := exec.CommandContext(ctx, bin, h.Command[1:]...)
	cmd.Dir = cwd
	cmd.Env = p.env()
	cmd.SysProcAttr = osproc.GroupAttr()
	cmd.Cancel = func() error { return osproc.StopGroup(cmd.Process.Pid, true) }
	cmd.WaitDelay = 250 * time.Millisecond
	cmd.Stdin = bytes.NewReader(raw)
	var out, stderr boundedBuffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	// The node and manager entry points reap inherited children before constructing the hook engine.
	if err := cmd.Start(); err != nil {
		return CommandResult{}, err
	}
	err = cmd.Wait()
	if runtime.GOOS != "windows" {
		_ = osproc.StopGroup(cmd.Process.Pid, true)
	}
	if ctx.Err() != nil {
		return CommandResult{}, ctx.Err()
	}
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		return CommandResult{ExitCode: exit.ExitCode(), Stdout: out.Bytes(), Stderr: stderr.Bytes()}, nil
	case err != nil:
		return CommandResult{}, err
	case out.overflow:
		return CommandResult{}, errors.New("hook response is too large")
	default:
		return CommandResult{Stdout: out.Bytes(), Stderr: stderr.Bytes()}, nil
	}
}

// env is all a hook command gets: no ticket and no credential of Persona's, and HookEnv, by which Persona's tool
// clients refuse a call the hook makes.
func (p Process) env() []string {
	env := []string{"PATH=" + p.Path, hookwire.HookEnv + "=1"}
	for _, name := range []string{"LANG", "LC_ALL", "SYSTEMROOT", "WINDIR"} {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	return env
}

func hookExecutable(name, cwd, path string) (string, error) {
	if filepath.IsAbs(name) {
		return exec.LookPath(name)
	}
	if fullPath(name) { // another system's: joined to the folder, it would name a file the folder holds
		return "", errors.New("hook executable not found")
	}
	if strings.ContainsAny(name, `/\`) && filepath.IsAbs(cwd) {
		return exec.LookPath(filepath.Join(cwd, name))
	}
	for _, dir := range filepath.SplitList(path) {
		if filepath.IsAbs(dir) {
			if bin, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
				return bin, nil
			}
		}
	}
	return "", errors.New("hook executable not found")
}

// fullPath says whether name is a whole path, on this system or another.
func fullPath(name string) bool {
	return strings.HasPrefix(name, "/") || strings.HasPrefix(name, `\\`) ||
		len(name) > 2 && name[1] == ':' && (name[2] == '/' || name[2] == '\\') && 'a' <= name[0]|0x20 && name[0]|0x20 <= 'z'
}

type boundedBuffer struct {
	bytes.Buffer
	overflow bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	n := min(len(p), maxResponse-b.Len())
	_, _ = b.Buffer.Write(p[:n])
	b.overflow = b.overflow || n != len(p)
	return len(p), nil
}

// HookPath drops paths relative to the worktree, which an untrusted repo can control through its location.
func HookPath(path string) string {
	var dirs []string
	for _, dir := range filepath.SplitList(path) {
		if filepath.IsAbs(dir) {
			dirs = append(dirs, dir)
		}
	}
	return strings.Join(dirs, string(os.PathListSeparator))
}

type SecretResolver interface {
	HookSecret(context.Context, string) ([]byte, error)
}

type Webhook struct {
	Secrets SecretResolver
}

// canSign says whether w has the secrets a hook's request is signed with.
func (w Webhook) canSign() bool { return w.Secrets != nil }

// signs says whether run can sign a hook's request: a rule naming a secret is loaded only then. Sent unsigned it
// could not be trusted, and failing every time, one that fails closed would refuse everything it matches.
func signs(run HTTPRunner) bool {
	s, ok := run.(interface{ canSign() bool })
	return ok && s.canSign()
}

func (w Webhook) RunHTTP(ctx context.Context, h hookwire.HandlerConfig, in hookwire.Invocation) ([]byte, error) {
	url, err := url.Parse(h.URL)
	if err != nil || url.Host == "" || url.User != nil || (url.Scheme != "https" && url.Scheme != "http") {
		return nil, errors.New("invalid hook URL")
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url.String(), bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Persona-Hook-Id", in.InvocationID)
	req.Header.Set("X-Persona-Hook-Event", string(in.Event))
	if h.SecretRef != "" {
		if w.Secrets == nil {
			return nil, errors.New("hook secret resolver unavailable")
		}
		key, err := w.Secrets.HookSecret(ctx, h.SecretRef)
		if err != nil {
			return nil, errors.New("hook signing secret unavailable")
		}
		mac := hmac.New(sha256.New, key)
		_, _ = mac.Write(raw)
		req.Header.Set("X-Persona-Hook-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	client := http.Client{
		Transport:     &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("hook HTTP request failed")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("hook HTTP status %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if len(body) > maxResponse {
		return nil, errors.New("hook response is too large")
	}
	return body, err
}
