package claude

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func allowedEffort(m proto.ProviderModel, e string) bool {
	return e == "" || e == "auto" || !m.NoEffort && (len(m.Efforts) == 0 || slices.Contains(m.Efforts, e))
}

func refuseEffort(m proto.ProviderModel, effort string) error {
	if m.NoEffort {
		return &rpc.Error{Code: "invalid_effort", Message: fmt.Sprintf("model %q does not support effort %q; omit effort or use \"auto\"", m.ID, effort)}
	}
	if len(m.Efforts) > 0 {
		return &rpc.Error{Code: "invalid_effort", Message: fmt.Sprintf("model %q does not support effort %q (supported: %s)", m.ID, effort, strings.Join(m.Efforts, ", "))}
	}
	return refuse("invalid_effort")
}

func (l LauncherSpec) selection(model, effort string) (proto.ProviderModel, error) {
	id := cmp.Or(model, l.Model)
	for _, m := range l.Catalog {
		if m.ID == id {
			if !l.CatalogOnly {
				// The declaration supplies metadata without locking the model or its effort.
				return proto.ProviderModel{ContextWindow: m.ContextWindow}, nil
			}
			if !allowedEffort(m, effort) {
				return proto.ProviderModel{}, refuseEffort(m, effort)
			}
			return m, nil
		}
	}
	if !l.CatalogOnly {
		return proto.ProviderModel{}, nil
	}
	return proto.ProviderModel{}, &rpc.Error{Code: "invalid_model", Message: fmt.Sprintf("model %q is not in launcher %q catalog", id, l.Name)}
}

// Both a detached runner and an embedded runtime store state under companions.
func (r *Runtime) policyRoot() string {
	if r.cfg.State == "" {
		return ""
	}
	return filepath.Dir(filepath.Dir(r.cfg.State))
}

// Never search the other accounts' projects when a scoped transcript is missing.
func (r *Runtime) transcriptPath(s *session) string {
	id := s.transcript()
	if !validUUID(id) {
		return ""
	}
	dir, err := launchpolicy.ClaudeDirectory(r.policyRoot(), s.launch.Launcher)
	if err != nil {
		return ""
	}
	if dir == "" {
		if s.launch.Isolated || r.cfg.Transcript == nil {
			return ""
		}
		return r.cfg.Transcript(id)
	}
	projects := filepath.Join(dir, "projects")
	entries, _ := os.ReadDir(projects)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		p := filepath.Join(projects, entry.Name(), id+".jsonl")
		if st, err := os.Lstat(p); err == nil && st.Mode().IsRegular() {
			return p
		}
	}
	return ""
}
