// Package launchpolicy applies computer-local settings at the last launcher
// boundary, after login shell initialization and provider configuration.
package launchpolicy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

const Filename = "launcher-environment.json"

type policy struct {
	Env                     map[string]string        `json:"env"`
	Proxy                   string                   `json:"proxy"`
	Strip                   bool                     `json:"strip_proxy_env"`
	RestrictedAssetRecovery *RestrictedAssetRecovery `json:"restricted_asset_recovery,omitempty"`
}

func read(root, name string) (policy, error) {
	if root == "" {
		return policy{}, nil
	}
	data, err := os.ReadFile(filepath.Join(root, Filename))
	if errors.Is(err, os.ErrNotExist) {
		return policy{}, nil
	}
	if err != nil {
		return policy{}, fmt.Errorf("cannot read %s", Filename)
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	var entries map[string]policy
	if d.Decode(&entries) != nil || entries == nil || d.Decode(new(any)) != io.EOF {
		return policy{}, fmt.Errorf("invalid %s", Filename)
	}
	p := entries[name]
	if p.Proxy != "" {
		u, err := url.Parse(p.Proxy)
		if err != nil || u.Hostname() == "" || !slices.Contains([]string{"http", "https", "socks5", "socks5h"}, u.Scheme) {
			return policy{}, fmt.Errorf("invalid proxy in %s", Filename)
		}
	}
	for k, v := range p.Env {
		if !shellcmd.AssignRe.MatchString(k+"=") || strings.Contains(k, "=") || strings.ContainsRune(v, 0) ||
			strings.HasPrefix(k, "PERSONA_") || strings.HasPrefix(k, "JARVIS_") || k == "HOME" || k == "USERPROFILE" || strings.HasPrefix(k, "XDG_") || k == "ANTIGRAVITY_CLI_CONFIG_DIR" {
			return policy{}, fmt.Errorf("invalid or reserved environment variable in %s", Filename)
		}
	}
	if p.RestrictedAssetRecovery != nil {
		if err := p.RestrictedAssetRecovery.Validate(); err != nil {
			return policy{}, fmt.Errorf("invalid restricted_asset_recovery in %s: %w", Filename, err)
		}
	}
	return p, nil
}

// ClaudeDirectory returns only the explicitly configured, private CLI home.
func ClaudeDirectory(root, name string) (string, error) {
	p, err := read(root, name)
	if err != nil {
		return "", err
	}
	dir := p.Env["CLAUDE_CONFIG_DIR"]
	if dir == "" {
		return "", nil
	}
	if !filepath.IsAbs(dir) {
		return "", errors.New("relative launcher profile directory")
	}
	dir = filepath.Clean(dir)
	actual, err := filepath.EvalSymlinks(dir)
	resolvedRoot, rootErr := filepath.EvalSymlinks(root)
	rel, relErr := filepath.Rel(root, dir)
	if err != nil || rootErr != nil || relErr != nil || actual != filepath.Join(resolvedRoot, rel) || !strings.HasPrefix(rel, "harness-homes"+string(filepath.Separator)) {
		return "", errors.New("invalid launcher profile location")
	}
	for _, path := range []string{dir, filepath.Join(dir, "projects")} {
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
			return "", errors.New("launcher profile requires private directories")
		}
	}
	return dir, nil
}

func bypass(lists ...string) string {
	seen := map[string]bool{}
	var out []string
	for _, list := range append(lists, "127.0.0.1,localhost,::1") {
		for part := range strings.SplitSeq(list, ",") {
			entry := strings.TrimSpace(part)
			if key := strings.ToLower(entry); entry != "" && !seen[key] {
				seen[key] = true
				out = append(out, entry)
			}
		}
	}
	return strings.Join(out, ",")
}

// changes returns only launcher overrides. The shell and direct exec paths
// use the same merge, without forwarding the rest of the node's environment.
func (p policy) changes(base []string) (map[string]string, []string) {
	current := map[string]string{}
	for _, entry := range base {
		k, v, _ := strings.Cut(entry, "=")
		current[k] = v
	}
	set := make(map[string]string)
	var unset []string
	proxied := false
	for _, upper := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY"} {
		lower := strings.ToLower(upper)
		value, override := p.Env[upper]
		if !override {
			value, override = p.Env[lower]
		}
		if p.Proxy != "" && upper != "ALL_PROXY" && !override {
			value, override = p.Proxy, true
		}
		switch {
		case override:
			set[upper], set[lower] = value, value
			proxied = proxied || value != "" || p.Env[lower] != ""
		case p.Strip || p.Proxy != "":
			unset = append(unset, upper, lower)
		default:
			proxied = proxied || current[upper] != "" || current[lower] != ""
		}
	}
	maps.Copy(set, p.Env)
	if proxied || set["NO_PROXY"] != "" || set["no_proxy"] != "" {
		list := bypass(current["NO_PROXY"], current["no_proxy"], set["NO_PROXY"], set["no_proxy"])
		set["NO_PROXY"], set["no_proxy"] = list, list
	}
	return set, unset
}

// Apply returns a new environment when a launcher needs overrides. Inherited
// bypasses survive even when a managed provider replaces its proxy settings.
func Apply(root, name string, base []string, inherited ...string) ([]string, error) {
	p, err := read(root, name)
	if err != nil {
		return nil, err
	}
	set, unset := p.changes(base)
	if len(set)+len(unset) == 0 {
		return base, nil
	}
	if v, ok := set["NO_PROXY"]; ok && len(inherited) > 0 {
		set["NO_PROXY"] = bypass(append([]string{v}, inherited...)...)
		set["no_proxy"] = set["NO_PROXY"]
	}
	out := make([]string, 0, len(base)+len(set))
	for _, entry := range base {
		k, _, _ := strings.Cut(entry, "=")
		if _, ok := set[k]; !ok && !slices.Contains(unset, k) {
			out = append(out, entry)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(set)) {
		out = append(out, k+"="+set[k])
	}
	return out, nil
}

// PinProxy keeps a CLI's settings overlay from undoing the process policy.
// Only proxy keys belong here, never the launcher's other environment values.
func PinProxy(root, name string, settings map[string]any, user map[string]string, base []string) error {
	p, err := read(root, name)
	if err != nil {
		return err
	}
	entries := slices.Clone(base)
	for k, v := range settings {
		if value, ok := v.(string); ok {
			entries = append(entries, k+"="+value)
		}
	}
	set, unset := p.changes(entries)
	for _, k := range unset {
		settings[k] = ""
	}
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		if v, ok := set[k]; ok {
			settings[k] = v
		}
	}
	if v, ok := set["NO_PROXY"]; ok {
		lists := []string{v, user["NO_PROXY"], user["no_proxy"]}
		for _, entry := range base {
			if k, v, _ := strings.Cut(entry, "="); k == "NO_PROXY" || k == "no_proxy" {
				lists = append(lists, v)
			}
		}
		list := bypass(lists...)
		settings["NO_PROXY"], settings["no_proxy"] = list, list
	}
	return nil
}

// Shell prepares the selected launcher after the shell's rc files. No proxy
// address or configuration value travels in argv or a saved launch spec.
func Shell(program, root, name string) string {
	if program == "" || root == "" {
		return ""
	}
	q := shellcmd.QuotePOSIX
	return `if [ -f ` + q(filepath.Join(root, Filename)) + ` ] || [ -n "${HTTP_PROXY-}${HTTPS_PROXY-}${ALL_PROXY-}${http_proxy-}${https_proxy-}${all_proxy-}" ]; then __persona_env=$(` + q(program) + " node-launch-env " + q(root) + " " + q(name) + `) || exit 1; builtin eval -- "$__persona_env" || exit 1; unset __persona_env; fi && `
}

// WriteShell writes only validated identifiers and single-quoted literal
// values for the invoking shell. No user-provided shell code is evaluated.
func WriteShell(w io.Writer, args, base []string) error {
	if len(args) != 2 {
		return errors.New("expected node directory and launcher")
	}
	p, err := read(args[0], args[1])
	if err != nil {
		return err
	}
	set, unset := p.changes(base)
	if len(unset) > 0 {
		fmt.Fprintln(w, "unset "+strings.Join(unset, " "))
	}
	for _, k := range slices.Sorted(maps.Keys(set)) {
		fmt.Fprintf(w, "export %s=%s\n", k, shellcmd.QuotePOSIX(set[k]))
	}
	return nil
}
