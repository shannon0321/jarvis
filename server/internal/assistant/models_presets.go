package assistant

import (
	"cmp"
	"context"
	_ "embed"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

//go:embed presets_builtin.json
var builtinPresetsJSON string

type LauncherPreset = assistantwire.LauncherPreset

func (s *Service) launcherPresets(ctx context.Context) []LauncherPreset {
	return s.catalog.Presets(ctx, s.requestCtxLang(ctx))
}

func (s *Service) presetByID(ctx context.Context, id string) (LauncherPreset, bool) {
	return s.catalog.Preset(ctx, s.requestCtxLang(ctx), id)
}

func (s *Service) presetModels(ctx context.Context, machine, name string, rows proto.LauncherModels) proto.LauncherModels {
	return s.catalog.PresetModels(ctx, s.requestCtxLang(ctx), machine, name, rows)
}

type launcherPresetsSource struct{ s *Service }

func (p launcherPresetsSource) PluginPresets(ctx context.Context) ([]LauncherPreset, error) {
	var res struct {
		Presets []LauncherPreset `json:"presets"`
	}
	err := p.s.appCall(ctx, AppPlugins, assistantwire.PluginsPresets, map[string]any{}, &res)
	return res.Presets, err
}

func (p launcherPresetsSource) ManagedPresetProviders(ctx context.Context) []models.PresetProvider {
	launchers := p.s.storedLaunchers(ctx)
	out := make([]models.PresetProvider, 0, len(launchers))
	for _, l := range launchers {
		out = append(out, models.PresetProvider{Name: l.Name, DisplayName: l.DisplayName, Kind: l.Kind, Preset: l.Preset, BaseURL: l.BaseURL, Models: l.Models})
	}
	return out
}

func (p launcherPresetsSource) KnownLauncher(ctx context.Context, machine, name string) (proto.Launcher, bool) {
	return p.s.launcherRow(ctx, machine, name)
}

// presetFill fills in what a launcher added from a preset leaves empty.
func (s *Service) presetFill(ctx context.Context, in *launcherInput) error {
	if in.Preset == "" {
		return nil
	}
	pr, ok := s.presetByID(ctx, in.Preset)
	if !ok {
		return errNoPreset
	}
	if in.Kind == "" {
		in.Kind = pr.Kind
	}
	if in.API == "" {
		in.API = pr.API
	}
	if in.BaseURL == "" {
		in.BaseURL = pr.BaseURL
	}
	if in.Auth == "" {
		in.Auth = pr.Auth
	}
	if in.Model == "" {
		in.Model = models.PresetModel(pr)
	}
	if in.SmallModel == "" && in.Kind != "api" {
		in.SmallModel = pr.SmallModel
	}
	return nil
}

// presetDisplayName is the display name a provider gets when the hub named it from preset (launcherNameFor gave it
// n, 1 for the bare slug): the preset's localized name, with the same number after it when n > 1 ("Zhipu GLM 2"), so
// two providers from one preset tell apart in Model configuration. A provider the user named keeps showing that name.
func (s *Service) presetDisplayName(ctx context.Context, preset string, n int) string {
	pr, ok := s.presetByID(ctx, preset)
	if !ok {
		return ""
	}
	return numberedName(cmp.Or(pr.DisplayName, pr.Name), n)
}

// numberedName is a display name the hub gives a provider it named with n (1 for the bare slug): with the same number
// after it when n > 1 ("Zhipu GLM 2"), name cut so the whole fits models.MaxDisplayName (a long gateway host).
func numberedName(name string, n int) string {
	suffix := ""
	if n > 1 {
		suffix = " " + strconv.Itoa(n)
	}
	if r := []rune(name); len(r)+len(suffix) > models.MaxDisplayName {
		name = strings.TrimRight(string(r[:models.MaxDisplayName-len(suffix)]), ".- ")
	}
	return name + suffix
}

// launcherNameFor is the name a provider added from preset gets when none is given: the vendor's slug, -2, -3… after
// it while taken. n is 1 for the bare slug, else the number after it.
func launcherNameFor(preset string, taken func(string) bool) (name string, n int) {
	return freeLauncherName(cmp.Or(launcherSlug(models.PresetSlug(preset)), "provider"), taken)
}

// customLauncherName is the name a provider added without a preset gets when none is given (#5029): the slug of its
// display name, else of its gateway's host (gw.example.com → gw-example-com), else provider; -2, -3… after it while
// taken. n is as launcherNameFor's.
func customLauncherName(displayName, host string, taken func(string) bool) (name string, n int) {
	return freeLauncherName(cmp.Or(launcherSlug(displayName), launcherSlug(host), "provider"), taken)
}

// launcherSlug is s made to fit the launcher name rule (managedLauncherName): lower case, each run of other characters
// one -, none at either end, at most 40 bytes, p- before a leading digit. "" when nothing of s is left ("智谱").
func launcherSlug(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' {
			b.WriteRune(r)
			dash = false
		} else if !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	slug := strings.Trim(b.String(), "-")
	if len(slug) > 40 {
		slug = strings.TrimRight(slug[:40], "-")
	}
	if slug != "" && slug[0] >= '0' && slug[0] <= '9' {
		slug = "p-" + slug
	}
	return slug
}

// freeLauncherName is base while no launcher has it (taken) and no route keeps it (models.ReservedLauncherName), else the
// first free one of base-2, base-3…; n is 1 for base itself, else the number after it.
func freeLauncherName(base string, taken func(string) bool) (name string, n int) {
	used := func(n string) bool { return taken(n) || models.ReservedLauncherName(n) }
	if !used(base) {
		return base, 1
	}
	for i := 2; ; i++ {
		if n := base + "-" + strconv.Itoa(i); !used(n) {
			return n, i
		}
	}
}

// launcherNamed is the launcher called name in list.
func launcherNamed(list []proto.Launcher, name string) (proto.Launcher, bool) {
	for _, l := range list {
		if l.Name == name {
			return l, true
		}
	}
	return proto.Launcher{}, false
}
