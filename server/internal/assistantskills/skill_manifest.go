package assistantskills

import (
	"context"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/lazyre"

	"gopkg.in/yaml.v3"
)

// Limits on the files of a skill directory that its digest reads, and on its SKILL.md manifest.
const (
	MaxImportExpanded = 16 << 20
	MaxImportFile     = 4 << 20
	MaxImportEntries  = 512
	MaxImportDepth    = 12
	maxManifest       = 64 << 10
)

// ImportError has a stable reason code. Never expose filesystem errors or file content.
type ImportError struct{ Code string }

func (e *ImportError) Error() string { return e.Code }
func importErr(code string) error    { return &ImportError{Code: code} }

var importName = lazyre.New(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

func windowsReserved(s string) bool {
	base := strings.ToLower(strings.SplitN(s, ".", 2)[0])
	switch base {
	case "con", "prn", "aux", "nul", "clock$", "conin$", "conout$":
		return true
	}
	suffix := strings.TrimPrefix(strings.TrimPrefix(base, "com"), "lpt")
	return suffix != base && strings.Contains("0123456789¹²³", suffix) && len([]rune(suffix)) == 1
}

func safeImportName(s string) bool {
	return len(s) <= 64 && importName.MatchString(s) && !windowsReserved(s)
}

// ValidName says whether the importer takes name as a skill's name (and so its directory's): lowercase letters and
// digits in words joined by single hyphens, at most 64 bytes, and no name Windows reserves.
type importContextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r *importContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func importMetadata(b []byte) (string, string, error) {
	if !utf8.Valid(b) {
		return "", "", importErr("skill_manifest_utf8")
	}
	if len(b) > maxManifest {
		return "", "", importErr("skill_zip_limits")
	}
	lines := strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
	if len(lines) < 3 || lines[0] != "---" {
		return "", "", importErr("skill_manifest_yaml")
	}
	end := 0
	for n := 1; n < len(lines); n++ {
		if lines[n] == "---" {
			end = n
			break
		}
	}
	if end == 0 {
		return "", "", importErr("skill_manifest_yaml")
	}
	var document yaml.Node
	d := yaml.NewDecoder(strings.NewReader(strings.Join(lines[1:end], "\n")))
	if err := d.Decode(&document); err != nil || len(document.Content) != 1 {
		return "", "", importErr("skill_manifest_yaml")
	}
	var extra yaml.Node
	if d.Decode(&extra) != io.EOF || !plainYAML(&document, 0) || document.Content[0].Kind != yaml.MappingNode {
		return "", "", importErr("skill_manifest_yaml")
	}
	values := map[string]*yaml.Node{}
	nodes := document.Content[0].Content
	for n := 0; n < len(nodes); n += 2 {
		values[nodes[n].Value] = nodes[n+1]
	}
	value := func(key string) (string, error) {
		v := values[key]
		if v == nil || v.Kind != yaml.ScalarNode || v.Tag != "!!str" || strings.TrimSpace(v.Value) == "" {
			return "", importErr("skill_manifest_" + key)
		}
		return v.Value, nil
	}
	name, err := value("name")
	if err != nil {
		return "", "", err
	}
	desc, err := value("description")
	if err != nil {
		return "", "", err
	}
	if !safeImportName(name) {
		return "", "", importErr("skill_name_unsafe")
	}
	if len(desc) > 4096 {
		return "", "", importErr("skill_manifest_description")
	}
	return name, strings.TrimSpace(desc), nil
}

func plainYAML(n *yaml.Node, depth int) bool {
	if depth > 20 || n.Kind == yaml.AliasNode || n.Anchor != "" {
		return false
	}
	switch n.Tag {
	case "", "!!map", "!!seq", "!!str", "!!bool", "!!int", "!!float", "!!null", "!!timestamp":
	default:
		return false
	}
	if n.Kind == yaml.MappingNode {
		keys := map[string]bool{}
		for p := 0; p < len(n.Content); p += 2 {
			k := n.Content[p]
			if k.Kind != yaml.ScalarNode || k.Tag != "!!str" || keys[k.Value] {
				return false
			}
			keys[k.Value] = true
		}
	}
	for _, c := range n.Content {
		if !plainYAML(c, depth+1) {
			return false
		}
	}
	return true
}
