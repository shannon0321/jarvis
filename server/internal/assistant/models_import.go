package assistant

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// Importing shell aliases as managed providers (#2455, #5024, docs/assistant/model-config.md "Importing providers from
// shell aliases"): the node's launchers.zshrc reads a machine's `alias x="K=V … claude [args]"` lines from ~/.zshrc,
// ~/.bashrc and ~/.bash_aliases with their env (keys included, only over this RPC); the hub groups them by base URL +
// key into providers, or makes one provider of each alias (split). The preview never carries a key, headers or an env
// value; importing reads them again and keeps them in the hub, sealed.

type zshrcAlias = models.ShellAlias
type importedProvider = models.ImportedProvider
type importSource = models.ImportSource
type importBody = models.ImportRequest
type importResult = models.ImportResult

// errNoSuchMachine: the import names a machine the hub does not have.
var errNoSuchMachine = i18n.Err("assistant-models_import.err_no_machine")

// zshrcAliases asks machine's node for the claude aliases of its shell files (a var so tests give their own).
var zshrcAliases = func(ctx context.Context, s *Service, machine string) ([]zshrcAlias, error) {
	if _, ok := s.device(ctx, machine); !ok {
		return nil, errNoSuchMachine
	}
	var out struct {
		Aliases []zshrcAlias `json:"aliases"`
	}
	err := s.call(ctx, machine, assistantwire.DeviceLaunchersZshrc, struct{}{}, &out)
	return out.Aliases, err
}

// importGroups is machine's aliases (only the one named alias, when it is not "") merged against the stored
// providers, and those providers.
func (s *Service) importGroups(ctx context.Context, machine, alias string) ([]models.ImportGroup, []storedLauncher, error) {
	aliases, err := zshrcAliases(ctx, s, machine)
	if err != nil {
		return nil, nil, err
	}
	if alias != "" {
		aliases = slices.DeleteFunc(slices.Clone(aliases), func(a zshrcAlias) bool { return a.Alias != alias })
	}
	stored, known, err := s.storedKnown(ctx)
	if err != nil {
		return nil, nil, err
	}
	return models.MergeShellAliases(machine, aliases, known), stored, nil
}

// storedKnown is the stored providers (read under the models lock) and each as an import matches against it.
func (s *Service) storedKnown(ctx context.Context) ([]storedLauncher, []models.KnownProvider, error) {
	s.models.mu.Lock()
	stored, err := s.readStoredLaunchers(ctx)
	s.models.mu.Unlock()
	if err != nil {
		return nil, nil, err
	}
	known, err := models.KnownProviders(stored, s.openKey)
	if err != nil {
		return nil, nil, err
	}
	return stored, known, nil
}

// importErr answers a failed launchers.zshrc: 404 for an unknown machine, 503 offline, 409 node_outdated.
func importErr(w http.ResponseWriter, err error) {
	var re *rpc.Error
	switch {
	case errors.Is(err, errManagedLaunchersRead):
		apierr.Write(w, http.StatusInternalServerError, err)
	case errors.Is(err, errNoSuchMachine):
		apierr.Write(w, http.StatusNotFound, err)
	case errors.Is(err, apierr.ErrOffline):
		apierr.WriteCode(w, http.StatusServiceUnavailable, "offline", i18n.Err("assistant-models_import.err_offline"))
	case errors.As(err, &re) && strings.HasPrefix(re.Message, "unknown method"):
		apierr.WriteCode(w, http.StatusConflict, proto.CodeNodeOutdated, i18n.Err("assistant-models_import.outdated"))
	default:
		apierr.Call(w, err)
	}
}

// importTaken are the names a provider an import creates cannot take: every launcher Persona lists (the rc-file ones
// of every computer, the stored providers).
func (s *Service) importTaken(ctx context.Context, rc []zshrcLaunchers, stored []storedLauncher) map[string]bool {
	taken := map[string]bool{}
	for _, v := range s.launcherViewsFrom(ctx, rc, stored) {
		taken[v.Name] = true
	}
	return taken
}

func (s *Service) withImportSources(ctx context.Context, f importHideFacts, g *models.ImportGroup) error {
	target := models.ImportTarget(*g, f.stored)
	for i, src := range g.Sources {
		checked, err := s.aliasHide(ctx, f, src.Alias, target, g.Key())
		if err != nil {
			return err
		}
		checked.File = src.File
		g.Sources[i] = checked
	}
	for i := range g.Alternatives() {
		if err := s.withImportSources(ctx, f, &g.Alternatives()[i]); err != nil {
			return err
		}
	}
	return nil
}

// withoutHide answers every alias of g and its variants hide none: the preview could not tell.
func withoutHide(g *models.ImportGroup) {
	for i := range g.Sources {
		g.Sources[i] = importSource{Alias: g.Sources[i].Alias, File: g.Sources[i].File, Hide: hideNone}
	}
	for i := range g.Alternatives() {
		withoutHide(&g.Alternatives()[i])
	}
}

// importPreviewSources fills the preview's hide checks. Only when Persona lists one of the aliases are the facts read
// at all; when they cannot be read, or a check fails, the preview still answers, every alias none (logged): the
// preview never fails over hiding, the import refuses to hide what it cannot check.
func (s *Service) importPreviewSources(ctx context.Context, machine string, rc []zshrcLaunchers, stored []storedLauncher, groups []models.ImportGroup) {
	listed := importHideFacts{rc: rc, stored: stored}
	if slices.ContainsFunc(groups, func(g models.ImportGroup) bool { return slices.ContainsFunc(g.Aliases, listed.listed) }) {
		f, err := s.importHideFacts(ctx, machine, rc, stored)
		for i := 0; err == nil && i < len(groups); i++ {
			err = s.withImportSources(ctx, f, &groups[i])
		}
		if err == nil {
			return
		}
		s.logf("launchers import: %s: hide check: %v", machine, err)
	}
	for i := range groups {
		withoutHide(&groups[i])
	}
}

// importRemoteAliases asks, before the import takes the lock, the other computers its hide check will ask: the same
// check (aliasHide) on what it would import as things are now, its answers kept. Under the lock the check reads only
// these. Nothing when it is not hiding, or what the check reads cannot be read (the import then refuses anyway).
func (s *Service) importRemoteAliases(ctx context.Context, groups []models.ImportGroup, in importBody, rc []zshrcLaunchers, stored []storedLauncher) map[string]remoteAliases {
	picks, err := models.ImportPicks(groups, in)
	if !in.HideAliases || err != nil {
		return nil
	}
	ctx = withSettingsMemo(ctx) // read-only
	f, err := s.importHideFacts(ctx, in.Machine, rc, stored)
	if err != nil {
		return nil
	}
	for _, g := range picks {
		target := models.ImportTarget(g, stored)
		for _, alias := range g.Aliases {
			if _, err := s.aliasHide(ctx, f, alias, target, g.Key()); err != nil {
				return f.remote
			}
		}
	}
	return f.remote
}

// errImportNotHidden: the providers were saved but launchers.hidden was not (a store that writes one setting at a time).
var errImportNotHidden = i18n.Err("assistant-models_import.err_not_hidden")

// importLaunchers saves the picked groups: new ones created, ones already stored get the new models only; a split
// group the same way for each of its aliases. With hide, under the same lock, each imported alias whose hide check
// against the providers as saved is ok joins launchers.hidden.
// rc (s.zshrcLaunchers) and remote (other computers' aliases, importRemoteAliases) are read before the lock: under
// it no node is asked, and a computer not asked before counts as elsewhere.
func (s *Service) importLaunchers(ctx context.Context, groups []models.ImportGroup, in importBody, rc []zshrcLaunchers, remote map[string]remoteAliases) (importResult, error) {
	res := importResult{Created: []string{}, Updated: []string{}, Hidden: []string{}, Kept: []importSource{}}
	if _, err := models.ImportPicks(groups, in); err != nil {
		return res, err
	}
	s.models.mu.Lock()
	defer s.models.mu.Unlock()
	list, err := s.readStoredLaunchers(ctx)
	if err != nil {
		return res, err
	}
	known, err := models.KnownProviders(list, s.openKey)
	if err != nil {
		return res, err
	}
	list, landed, err := s.catalog.PrepareImport(groups, in, list, known, s.importTaken(ctx, rc, list), &res, s.sealKey)
	if err != nil {
		return res, err
	}
	if in.HideAliases {
		// Checked against the list as it is saved, before it is: a failed check leaves everything as it was. Nothing is
		// written until the checks are done, so they share one read of each setting.
		hctx := withSettingsMemo(ctx)
		f, err := s.importHideFacts(hctx, in.Machine, rc, list)
		if err != nil {
			return res, err
		}
		f.ask, f.remote = false, maps.Clone(remote) // no node is asked under the lock
		if f.remote == nil {
			f.remote = map[string]remoteAliases{}
		}
		for _, a := range landed {
			j := slices.IndexFunc(list, func(l storedLauncher) bool { return l.Name == a.Provider })
			if j < 0 {
				continue
			}
			src, err := s.aliasHide(hctx, f, a.Alias, list[j], a.Key)
			if err != nil {
				return res, err
			}
			switch src.Hide {
			case hideOK:
				res.Hidden = append(res.Hidden, a.Alias)
			case hideInUse, hideElsewhere:
				res.Kept = append(res.Kept, src)
			}
		}
	}
	if len(res.Hidden) == 0 {
		return res, s.storeManagedLaunchers(ctx, list)
	}
	// launchers.hidden only: the shell files stay as they are, and Hidden restores an alias. Read again here, not
	// from the checks' memo: under the lock, so no other hide or restore is lost.
	hidden, err := s.readHiddenLaunchers(ctx)
	if err != nil {
		return res, err
	}
	for _, a := range res.Hidden {
		if !slices.Contains(hidden, a) {
			hidden = append(hidden, a)
		}
	}
	err = s.storeManagedAnd(ctx, list, map[string]any{launchersHiddenKey: hidden}) // one transaction
	if errors.Is(err, errNoSettingsBatch) {
		if err := s.storeManagedLaunchers(ctx, list); err != nil {
			return res, err
		}
		if err := s.putSetting(ctx, launchersHiddenKey, hidden); err != nil {
			s.logf("launchers import: providers saved, aliases not hidden: %v", err)
			return res, errImportNotHidden
		}
		return res, nil
	}
	return res, err
}

// importPreview is GET /api/v1/launchers/import for the route and the settings tool: never a key, headers or env.
func (s *Service) importPreview(ctx context.Context, machine, alias string) ([]importedProvider, error) {
	groups, stored, err := s.importGroups(ctx, machine, alias)
	if err != nil {
		return nil, err
	}
	ctx = withSettingsMemo(ctx) // read-only from here: every alias's check resolves the same purposes
	rc := s.zshrcLaunchers(ctx, false)
	models.AssignImportNames(groups, s.importTaken(ctx, rc, stored))
	s.importPreviewSources(ctx, machine, rc, stored, groups)
	providers := make([]importedProvider, 0, len(groups))
	for _, g := range groups {
		providers = append(providers, g.Preview()) // the key, headers and env stay in g
	}
	return providers, nil
}

// errImportRead is a failure to read the machine's aliases or the stored providers, which importErr answers.
type errImportRead struct{ error }

// importAliases is POST /api/v1/launchers/import for the route and the settings tool; the nodes are asked unlocked.
func (s *Service) importAliases(ctx context.Context, in importBody) (importResult, error) {
	groups, stored, err := s.importGroups(ctx, in.Machine, in.Alias)
	if err != nil {
		return importResult{}, errImportRead{err}
	}
	rc := s.zshrcLaunchers(ctx, false)
	return s.importLaunchers(ctx, groups, in, rc, s.importRemoteAliases(ctx, groups, in, rc, stored))
}

func (s *Service) launcherImportRoutes() {
	s.handle("POST /api/v1/launchers/import/parse", s.parsePasteRoute)
	s.handle("GET /api/v1/launchers/import", func(w http.ResponseWriter, r *http.Request) {
		machine := r.URL.Query().Get("machine")
		if machine == "" {
			apierr.Write(w, http.StatusBadRequest, i18n.Err("assistant-models_import.err_machine_required"))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		providers, err := s.importPreview(ctx, machine, r.URL.Query().Get("alias"))
		if err != nil {
			importErr(w, err)
			return
		}
		apierr.WriteJSON(w, map[string]any{"machine": machine, "providers": providers})
	})
	s.handle("POST /api/v1/launchers/import", func(w http.ResponseWriter, r *http.Request) {
		var in importBody
		if err := decodeBody(w, r, &in, 64<<10); err != nil {
			writeBodyErr(w, err, err)
			return
		}
		if in.Machine == "" || len(in.Providers) == 0 {
			apierr.Write(w, http.StatusBadRequest, i18n.Err("assistant-models_import.err_machine_providers_required"))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		res, err := s.importAliases(ctx, in)
		if read := (errImportRead{}); errors.As(err, &read) {
			importErr(w, read.error)
			return
		}
		if err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, errManagedLaunchersRead) || errors.Is(err, errImportNotHidden) {
				status = http.StatusInternalServerError
			}
			apierr.Write(w, status, err)
			return
		}
		apierr.WriteJSON(w, res)
	})
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// pickerDefault is GET /api/v1/machines/{mid}/launchers's default: ?purpose=assistant for ordinary chats,
// task for computer-scoped scheduled-task inheritance, or "New Agent"'s agent.new when absent.
func (s *Service) pickerDefault(ctx context.Context, r *http.Request, picker []proto.Launcher) map[string]any {
	purpose := r.URL.Query().Get("purpose")
	if purpose == "assistant" || purpose == purposeMain {
		return s.assistantPickerDefaultFor(ctx, picker, purpose)
	}
	if purpose == "" {
		purpose = "agent.new"
	}
	if purpose == "task" && r.PathValue("mid") != "" {
		if b, err := s.taskModelBaseline(ctx, r.PathValue("mid")); err == nil {
			if b.Provider != "" {
				return b.LauncherPicker()
			}
		}
	}
	def := s.launcherDefault(ctx, purpose)
	if def == nil || def["provider"] == "" {
		return fallbackPickerDefault(picker)
	}
	return def
}

// fallbackPickerDefault returns the first installed non-external launcher in picker when no default is configured.
func fallbackPickerDefault(picker []proto.Launcher) map[string]any {
	for _, l := range picker {
		if l.Name == "" || proto.IsExternalLauncher(l.Name) || l.Source == proto.ExternalLauncherSource {
			continue
		}
		model := ""
		if l.Name != "claude" && listedRCLauncher(l) {
			model = l.Model
		}
		return (ModelBinding{Provider: launcherProvider(l.Name), Model: model}).LauncherPicker()
	}
	return nil
}

// launcherDefault is what a launcher picker shows as "Default: …": purpose's effective provider (the launcher's name),
// model and effort. Nil when purpose is not a launcher use.
func (s *Service) launcherDefault(ctx context.Context, purpose string) map[string]any {
	p, err := s.modelPurpose(ctx, purpose, s.modelProviders(ctx))
	if err != nil || p.Kind != "launcher" {
		return nil
	}
	return p.Effective.LauncherPicker()
}

func (s *Service) assistantPickerDefaultFor(ctx context.Context, picker []proto.Launcher, purpose string) map[string]any {
	b, err := s.resolveModel(ctx, purpose)
	if err != nil {
		return nil
	}
	if b.Provider == "" {
		return fallbackPickerDefault(picker)
	}
	name, launcher := strings.CutPrefix(b.Provider, "launcher.")
	if !launcher || name == "" {
		return nil // the main chat can start only a launcher, even if an older record holds a direct API ID
	}
	if b.Model == "" {
		if m, ok := s.managedNamed(ctx, name); ok {
			b.Model = m.Model
		} else if i := slices.IndexFunc(picker, func(l proto.Launcher) bool {
			return l.Name == name && name != "claude" && listedRCLauncher(l)
		}); i >= 0 {
			b.Model = picker[i].Model
		} else {
			lastSeen, _ := s.zshrcLaunchersLastSeen(ctx)
			views := s.launcherViewsOf(ctx, lastSeen)
			if i := slices.IndexFunc(views, func(v LauncherView) bool { return v.Name == name }); i >= 0 {
				b.Model = views[i].Model
			}
		}
	}
	return b.LauncherPicker()
}
