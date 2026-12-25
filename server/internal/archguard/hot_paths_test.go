package archguard

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type hotPathRule struct {
	path       string
	direct     []string
	transitive []string
}

// TestHotPathDependencies pins both imports and the dependency closure. An exact comparison rejects a new
// dependency and requires removing an allowance when the import goes away.
func TestHotPathDependencies(t *testing.T) {
	const wireSDK = "github.com/shannon0321/jarvis/sdk/go/wire"
	contracts := []string{"internal/aiwire", "internal/dialogwire", "internal/nodeproto", "internal/proto"}
	transcript := []string{
		"internal/compat", "internal/i18n", "internal/lazyre", "internal/modelretry",
		"internal/prompts", "internal/proto", "internal/textfmt", "internal/tokenuse", "internal/turnmodel",
	}
	// The native Codex collaboration projection picks the original nonblank task name through textfmt;
	// textfmt also uses the shared card wire contract.
	transcriptClosure := append(append(slices.Clone(contracts[:3]), transcript...), wireSDK)
	protoOnly := []string{"internal/proto"}
	rules := []hotPathRule{
		{"internal/devices/nodestate", nil, nil},
		{"internal/assistant/history", []string{"internal/assistantwire", "internal/conversationlog", "internal/proto", "internal/textfmt", "internal/transcript"},
			append(slices.Clone(transcriptClosure), "internal/assistantwire", "internal/connectorwire", "internal/conversationlog", "internal/devicewire", "internal/extwire", "internal/transcript")},
		{"internal/devices/sessionstream", []string{"internal/nodeproto", "internal/proto"}, contracts},
		{"internal/hub/itemframes", protoOnly, contracts},
		{"internal/hub/liveframes", protoOnly, contracts},
		{"internal/node/sessiondigest", protoOnly, contracts},
		{"internal/transcript", transcript, transcriptClosure},
		{"internal/hub/itemview", []string{wireSDK, "internal/i18n", "internal/proto", "internal/textfmt", "internal/transcript"},
			append(slices.Clone(transcriptClosure), "internal/transcript")},
	}
	paths := make([]string, 0, len(rules))
	for _, rule := range rules {
		paths = append(paths, rule.path)
		t.Run(rule.path+"/source-imports", func(t *testing.T) { checkSourceImports(t, rule) })
	}
	const format = `{{.ImportPath}}|{{join .Imports ","}}|{{join .Deps ","}}`
	for _, line := range goList(t, format, false, paths...) {
		root, imports, _ := strings.Cut(line, "|")
		direct, transitive, _ := strings.Cut(imports, "|")
		i := slices.IndexFunc(rules, func(r hotPathRule) bool { return importPath(r.path) == root })
		if i < 0 {
			t.Fatalf("unexpected package in hot path import graph: %s", root)
		}
		rule := rules[i]
		t.Run(rule.path, func(t *testing.T) {
			checkHotPath(t, "direct", rule.direct, strings.Split(direct, ","), false)
			// i18n contains the request locale decoder. The transcript and its item view inherit this dependency.
			acceptLocaleDependency := slices.Contains(rule.transitive, "internal/i18n")
			checkHotPath(t, "transitive", rule.transitive, strings.Split(transitive, ","), acceptLocaleDependency)
		})
	}
}

func checkHotPath(t *testing.T, label string, allowed, imports []string, requestLocale bool) {
	t.Helper()
	project := strings.TrimSuffix(modulePath, "server/")
	for _, dependency := range imports {
		switch {
		case dependency == "net/http" && !requestLocale, under(dependency, "database/sql"),
			under(dependency, "os/exec"), under(dependency, "github.com/jackc/pgx"),
			under(dependency, "github.com/mattn/go-sqlite3"), under(dependency, "modernc.org/sqlite"):
			t.Errorf("forbidden %s hot path dependency %s", label, dependency)
		}
	}
	actual := make([]string, 0, len(allowed))
	for _, dependency := range imports {
		if strings.HasPrefix(dependency, project) {
			actual = append(actual, strings.TrimPrefix(dependency, modulePath))
		}
	}
	for _, dependency := range actual {
		if !slices.Contains(allowed, dependency) {
			t.Errorf("unexpected %s hot path dependency %s", label, dependency)
		}
	}
	for _, dependency := range allowed {
		if !slices.Contains(actual, dependency) {
			t.Errorf("stale %s hot path allowance %s; remove it", label, dependency)
		}
	}
}

// Build-tagged adapters must obey the same layer boundary even when CI runs on Linux.
func checkSourceImports(t *testing.T, rule hotPathRule) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "..", rule.path, "*.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("locate %s sources: %v", rule.path, err)
	}
	allowed := slices.Clone(rule.direct)
	if rule.path == "internal/transcript" {
		allowed = append(allowed, "github.com/klauspost/compress/zstd", "golang.org/x/sys/windows")
	}
	seen := map[string]bool{}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		tree, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range tree.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(strings.SplitN(path, "/", 2)[0], ".") {
				continue
			}
			dep := strings.TrimPrefix(path, modulePath)
			seen[dep] = true
			if !slices.Contains(allowed, dep) {
				t.Errorf("%s imports %s outside its source dependency allowlist", file, dep)
			}
		}
	}
	for _, dep := range allowed {
		if !seen[dep] {
			t.Errorf("%s has a stale source dependency allowance for %s", rule.path, dep)
		}
	}
}
