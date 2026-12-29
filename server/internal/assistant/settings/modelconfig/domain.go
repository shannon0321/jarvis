// Package modelconfig is Settings › Models › Model configuration's write path: the update behind
// PATCH /api/v1/model-config/purposes/{id} and the persona_settings keys that change the same bindings (models.<purpose>
// and model_config.kb). Both go through one update, so they share its validation, revision check, save and the
// notices that follow a save.
package modelconfig

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Binding is what a purpose runs on.
type Binding = assistantwire.ModelBinding

// Facts are what the update reads of a purpose, as Settings › Model configuration shows it.
type Facts struct {
	ID, Kind            string
	Revision            int64
	Override, Effective Binding
	InheritedFrom       string
	Status              string
	// Fields are what may be set now; none for a use that follows its category.
	Fields, ProviderIDs, ConfigDirs []string
}

// Purpose is one purpose as the host read it, with the checks bound to what it read: its providers, launchers and
// computers at that moment.
type Purpose interface {
	Facts() Facts
	// Effective is what the purpose would run on with b saved as its own binding.
	Effective(ctx context.Context, b Binding) (Binding, error)
	// Validate is the model configuration's check of an effective binding.
	Validate(ctx context.Context, effective Binding) error
	// TakesEffort refuses an effort for an API purpose whose effective connection takes none.
	TakesEffort(ctx context.Context, effective Binding) error
	// Candidates reads an extension purpose's candidate models; the value is the host's, handed back to Save.
	Candidates(ctx context.Context, raw json.RawMessage) (any, error)
	// Save writes b at the purpose's revision, then tells what depends on the effective binding.
	Save(ctx context.Context, b, effective Binding, candidates any, setCandidates bool) error
	// DefaultModel is the model provider runs when none is chosen.
	DefaultModel(provider string) string
	// Test is Model Settings' "Test connection" of one provider, for this purpose; it saves nothing.
	Test(ctx context.Context, provider string) (machine string, check proto.LauncherCheck, err error)
	// View is the purpose as Settings › Model configuration shows it and its compatible providers, both for JSON.
	View(ctx context.Context) (purpose, providers any)
}

// Use is one built-in model use, as Settings › Model configuration lists it.
type Use struct {
	ID, Kind, Parent string
	// Own: it keeps a record of its own (a category, or a use set apart from its category); otherwise it follows Parent.
	Own bool
	// ConfigDirs: it chooses the profile its new conversations start in.
	ConfigDirs    bool
	ContextPolicy bool
}

type Dependencies struct {
	// Read reads purpose id against the providers in effect now.
	Read func(ctx context.Context, id string) (Purpose, error)
	// Lock is held from a purpose's read to its write: one change of the model configuration at a time.
	Lock sync.Locker
	// Once is a context in which a check that asked a computer keeps its answer.
	Once func(context.Context) context.Context
	// NotFound and Conflict are the host's errors for no such purpose and a record saved at another revision.
	NotFound, Conflict error
	// ModelID refuses what is not a model ID (a launcher purpose passes its model to the agent as --model).
	ModelID func(string) error
	// Uses are the built-in uses; each gets a models.<id> key.
	Uses          []Use
	ContextReport func(context.Context, string) any
	// Name is a built-in use's name in a language.
	Name     func(i18n.Lang, string) string
	Language func(context.Context) i18n.Lang
	// Approve shows a native owner card and applies op once the owner allows it.
	Approve func(context.Context, proto.Interaction, approval.Operation) (approval.Outcome, error)
	Now     func() time.Time
	// Guard saves a change of a use the main conversation runs on: save runs only once the launcher and model it
	// names ("" keeps what runs now) pass their live check on the main chat's computer, and the change then stays on
	// probation until a main turn succeeds. Nil: saved as is.
	Guard func(ctx context.Context, key, launcher, model string, save func(context.Context) error) error
}

type Domain struct{ deps Dependencies }

func New(deps Dependencies) *Domain {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	return &Domain{deps: deps}
}

// Failure is an update that was refused or failed, with the HTTP status the route answers it with: 400 for the
// request, 404 for no such purpose, 409 for a record saved at another revision, 500 for the rest.
type Failure struct {
	Status int
	Err    error
}

func (f *Failure) Error() string { return f.Err.Error() }
func (f *Failure) Unwrap() error { return f.Err }

func fail(status int, err error) *Failure { return &Failure{Status: status, Err: err} }

// planned is a checked update: the binding to save, what the purpose then runs on, and the candidates to save.
type planned struct {
	binding, effective Binding
	candidates         any
	setCandidates      bool
}

// Update is Settings › Model configuration's save of purpose id: in is checked against the purpose at its revision
// and saved as one change.
func (d *Domain) Update(ctx context.Context, id string, in Patch) *Failure {
	if in.Revision == nil || *in.Revision < 0 {
		return fail(http.StatusBadRequest, i18n.Err("assistant-models.err_revision_required"))
	}
	p, f := d.read(ctx, id)
	if f != nil {
		return f
	}
	level := p.Facts().Effective.Effort
	_ = json.Unmarshal(in.Effort, &level)
	if d.deps.Once != nil && !modelcatalog.Accepts("claude", nil, level) {
		// Not every CLI has it, so a computer may be asked what its launcher runs and lists: before anybody waits for the
		// lock, and not again under it.
		ctx = d.deps.Once(ctx)
		if _, f = d.plan(ctx, p, in); f != nil {
			return f
		}
	}
	d.deps.Lock.Lock()
	defer d.deps.Lock.Unlock()
	if p, f = d.read(ctx, id); f != nil {
		return f
	}
	out, f := d.plan(ctx, p, in)
	if f != nil {
		return f
	}
	if err := p.Save(ctx, out.binding, out.effective, out.candidates, out.setCandidates); err != nil {
		if errors.Is(err, d.deps.Conflict) {
			return fail(http.StatusConflict, err)
		}
		return fail(http.StatusInternalServerError, err)
	}
	return nil
}

func (d *Domain) read(ctx context.Context, id string) (Purpose, *Failure) {
	p, err := d.deps.Read(ctx, id)
	if err != nil {
		if errors.Is(err, d.deps.NotFound) {
			return nil, fail(http.StatusNotFound, err)
		}
		return nil, fail(http.StatusInternalServerError, err)
	}
	return p, nil
}

// plan checks in against p, read under the lock, and changes nothing.
func (d *Domain) plan(ctx context.Context, p Purpose, in Patch) (planned, *Failure) {
	bad := func(err error) (planned, *Failure) { return planned{}, fail(http.StatusBadRequest, err) }
	f := p.Facts()
	if len(f.Fields) == 0 {
		return bad(i18n.Err("assistant-models.err_purpose_readonly"))
	}
	if f.Revision != *in.Revision {
		return planned{}, fail(http.StatusConflict, d.deps.Conflict)
	}
	if present(in.ConfigDir) && len(f.ConfigDirs) == 0 {
		return bad(i18n.Err("assistant-models.err_config_dir_assistant_only"))
	}
	if present(in.Speed) && f.Kind != "launcher" {
		return bad(i18n.Err("assistant-models.err_speed"))
	}
	if present(in.PermissionMode) && f.Kind != "launcher" {
		return bad(i18n.Err("assistant-models.err_permission_mode_launcher_only"))
	}
	if present(in.ContextPolicy) && !slices.Contains(f.Fields, "context_policy") {
		return bad(contextpolicy.Refuse(contextpolicy.Unsupported))
	}
	b, err := in.Apply(f.Override)
	if err != nil {
		return bad(err)
	}
	out := planned{binding: b, setCandidates: in.Candidates != nil}
	if in.Candidates != nil {
		if out.candidates, err = p.Candidates(ctx, in.Candidates); err != nil {
			return bad(err)
		}
	}
	if f.Kind == "launcher" { // passed to an agent as --model: a model id
		if err := d.deps.ModelID(b.Model); err != nil {
			return bad(err)
		}
	}
	if out.effective, err = p.Effective(ctx, b); err != nil {
		return planned{}, fail(http.StatusInternalServerError, err)
	}
	if present(in.Effort) && f.Kind == "api" {
		if err := p.TakesEffort(ctx, out.effective); err != nil {
			return bad(err)
		}
	}
	if b != (Binding{}) {
		if err := p.Validate(ctx, out.effective); err != nil {
			return bad(err)
		}
	}
	return out, nil
}

// present: a patch field that is there and not null.
func present(raw json.RawMessage) bool { return raw != nil && string(raw) != "null" }
