// Package catalogsrc reads the declared model inventory of a launcher.
package catalogsrc

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type Dependencies struct {
	Exec            func(context.Context, []string, []string) ([]byte, error)
	Protocol        func(context.Context, bool) (proto.LauncherModels, error)
	SupportsContext func(proto.ModelContextCapability) bool
	ContextRules    []modelcatalog.ContextRule
	ContextEndpoint func(context.Context, string) (string, error)
	Env             map[string]string
}

type Reader struct{ deps Dependencies }

func New(deps Dependencies) Reader { return Reader{deps} }

// Output limits child stdout before a catalog decoder sees it.
func Output(cmd *exec.Cmd) ([]byte, error) {
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	const limit = 16 << 20
	data, readErr := io.ReadAll(io.LimitReader(stdout, limit+1))
	if len(data) > limit {
		_ = cmd.Cancel()
		readErr = fmt.Errorf("catalog output exceeds %d bytes", limit)
	}
	_ = stdout.Close()
	return data, cmp.Or(readErr, cmd.Wait())
}

// Fingerprint identifies the local inputs to discovery without running the launcher.
func Fingerprint(spec modelcatalog.CatalogSpec, execPath, managedRev, extraEnv string, rules ...modelcatalog.ContextRule) string {
	hash := sha256.New()
	write := json.NewEncoder(hash).Encode
	_ = write([]string{"v1", managedRev, extraEnv})
	_ = write(spec)
	_ = write(rules)
	stamp := func(path string) {
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			path = resolved
		}
		_ = write(path)
		if info, err := os.Stat(path); err == nil {
			_ = write([2]int64{info.ModTime().UnixNano(), info.Size()})
		}
	}
	stamp(execPath)
	watch := slices.Clone(spec.WatchFiles)
	for _, source := range []*modelcatalog.Source{&spec.Source, spec.FallbackSource, spec.SupplementSource} {
		if source == nil {
			continue
		}
		if source.Kind == "file" {
			watch = append(watch, source.Path)
		}
		if source.DefaultFrom != "" {
			watch = append(watch, source.DefaultFrom)
		}
	}
	slices.Sort(watch)
	for _, file := range slices.Compact(watch) {
		if file != "" {
			stamp(file)
		}
	}
	return hex.EncodeToString(hash.Sum(nil)[:16])
}

func (r Reader) Read(ctx context.Context, spec modelcatalog.CatalogSpec, refresh bool) (proto.LauncherModels, error) {
	var supplemental proto.LauncherModels
	var done chan struct{}
	if spec.SupplementSource != nil {
		done = make(chan struct{})
		go func() {
			defer close(done)
			supplemental, _ = r.read(ctx, *spec.SupplementSource, spec.Policy, refresh)
		}()
	}
	source := spec.Source
	out, err := r.read(ctx, source, spec.Policy, refresh)
	if (err != nil || len(out.Models) == 0) && spec.FallbackSource != nil && ctx.Err() == nil {
		if fallback, fallbackErr := r.read(ctx, *spec.FallbackSource, spec.Policy, refresh); fallbackErr == nil && len(fallback.Models) > 0 {
			out, err, source = fallback, nil, *spec.FallbackSource
		} else if err == nil && len(out.Models) == 0 && fallbackErr != nil {
			err = fallbackErr
		}
	}
	if done != nil {
		<-done
		if len(supplemental.Models) > 0 {
			out.Models = merge(out.Models, supplemental.Models, spec.SupplementSource.WindowSuffix)
			err = nil
		}
	}
	if err != nil {
		return out, err
	}
	out.Models = slices.Clone(out.Models)
	policy := modelcatalog.Policy{}
	if spec.Policy != nil {
		policy = modelcatalog.Policy(*spec.Policy)
	}
	defaultModel := spec.DefaultModel
	if defaultModel == "" && source.DefaultFrom != "" && !slices.ContainsFunc(out.Models, func(m proto.AgentModel) bool { return m.Default }) {
		defaultModel = readJSONDefaultModel(source.DefaultFrom)
	}
	matchedDefault := false
	for i := range out.Models {
		row := &out.Models[i]
		if defaultModel != "" {
			row.Default = row.ID == defaultModel
			matchedDefault = matchedDefault || row.Default
		}
		row.Aliases = slices.Clone(row.Aliases)
		for _, alias := range sortedAliases(spec.Aliases, row.ID) {
			row.Aliases = append(row.Aliases, alias)
		}
		if row.Efforts == nil && len(row.Variants) == 0 && source.Kind == "exec" {
			row.Efforts, row.DefaultEffort = policy.DefaultEfforts, policy.DefaultEffort
		}
	}
	if !matchedDefault && source.DefaultFrom != "" && source.Kind == "exec" && len(out.Models) > 0 &&
		!slices.ContainsFunc(out.Models, func(m proto.AgentModel) bool { return m.Default }) {
		out.Models[0].Default = true
	}
	out.AllowTypedModel = cmp.Or(spec.TypedModel(), out.AllowTypedModel)
	r.contextCapabilities(ctx, &out, spec)
	return out, nil
}

func readJSONDefaultModel(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	var doc struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return ""
	}
	return strings.TrimSpace(doc.Model)
}

func sortedAliases(aliases map[string]string, id string) []string {
	var out []string
	for alias, target := range aliases {
		if target == id {
			out = append(out, alias)
		}
	}
	slices.Sort(out)
	return out
}

func (r Reader) read(ctx context.Context, source modelcatalog.Source, policy *proto.CatalogPolicy, refresh bool) (proto.LauncherModels, error) {
	if source.TimeoutMS > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(min(source.TimeoutMS, int(modelcatalog.ProbeTimeout/time.Millisecond)))*time.Millisecond)
		defer cancel()
	}
	out := proto.LauncherModels{SupportsStartModel: true}
	var err error
	switch source.Kind {
	case "protocol":
		return r.deps.Protocol(ctx, refresh)
	case "static":
		out.Models = source.Models
	case "file":
		switch source.Format {
		case "codex_models_cache":
			out.Models = modelcatalog.CodexCacheModels(source.Path, source.DefaultFrom)
			out.SupportsStartModel, out.SupportsStartEffort = false, true
		default:
			var file *os.File
			file, err = os.Open(source.Path)
			if err == nil {
				defer file.Close()
				out.Models, err = parse(io.LimitReader(file, 16<<20), source.Format)
			}
		}
	case "exec":
		var data []byte
		data, err = r.deps.Exec(ctx, source.Argv, source.UnsetEnv)
		if err == nil {
			out.Models, err = parse(bytes.NewReader(data), source.Parser)
		}
	case "http":
		out.Models, err = r.httpModels(ctx, source, policy)
	default:
		err = fmt.Errorf("unknown catalog source %q", source.Kind)
	}
	return out, err
}

func parse(data io.Reader, format string) ([]proto.AgentModel, error) {
	if format == "tsv" {
		return modelcatalog.TSVModels(data)
	}
	var rows []proto.AgentModel
	decoder := json.NewDecoder(data)
	switch format {
	case "", "json_array":
		if err := decoder.Decode(&rows); err != nil {
			return nil, err
		}
	case "json_data_models", "json_models":
		var body struct{ Data, Models []proto.AgentModel }
		if err := decoder.Decode(&body); err != nil {
			return nil, err
		}
		rows = body.Data
		if rows == nil {
			rows = body.Models
		}
	default:
		return nil, fmt.Errorf("unknown catalog format %q", format)
	}
	rows = slices.DeleteFunc(rows, func(m proto.AgentModel) bool { return !proto.ValidModelID(m.ID) })
	for i := range rows {
		rows[i].Name = cmp.Or(rows[i].Name, rows[i].ID)
	}
	return rows, nil
}
