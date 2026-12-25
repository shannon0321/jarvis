package supervision

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// LegacyCatalogStart describes the old Codex companion wire: it accepts a
// caller-reserved ID and a start without input, but only advertises resume.
func LegacyCatalogStart(harness *proto.HarnessCapabilities, caps assistantwire.DriverCapabilities) bool {
	return caps.ResumeExisting && !caps.SeparateFirstInput && !caps.SupportsManagedRole(assistantwire.ManagedRoleLeader) &&
		harness != nil && harness.PersonaMcp && harness.PromptOptional && harness.InlineFirstPrompt
}

func PrepareBinding(id, todo, machine, role string, start map[string]any, at time.Time) assistantwire.SessionBinding {
	text, _ := start["prompt"].(string)
	images, _ := start["images"].([]proto.Image)
	driver, _ := start["launcher"].(string)
	cwd, _ := start["cwd"].(string)
	model, _ := start["model"].(string)
	effort, _ := start["effort"].(string)
	return assistantwire.SessionBinding{LaunchID: id, LogicalID: id, TodoID: todo, Machine: machine, Role: role, Cwd: cwd,
		State: assistantwire.SessionPrepared, PreparedAt: at,
		Intent: assistantwire.FirstIntent{ID: "first-input-" + id, Text: text, Images: images},
		Spec:   assistantwire.ModelSpec{Driver: driver, ModelID: model, Effort: effort, Provenance: "launch", Revision: 1}}
}

func SeparateFirstIntent(start map[string]any, binding assistantwire.SessionBinding) {
	delete(start, "client_msg_id")
	delete(start, "images")
	start["prompt"], start["first_input_deferred"] = "", true
	start["creation_id"], start["incarnation"] = binding.LaunchID, binding.LogicalID
}

func BindManagedRole(start map[string]any, binding assistantwire.SessionBinding) {
	start["session_id"] = binding.LogicalID
	start["managed_role"] = assistantwire.ManagedRoleStart{Role: binding.Role, LaunchID: binding.LaunchID, Epoch: binding.Epoch}
}

func RestoreFirstIntent(start map[string]any, intent assistantwire.FirstIntent) {
	if len(intent.Images) > 0 {
		start["images"] = intent.Images
	}
	start["prompt"] = intent.Text
	delete(start, "first_input_deferred")
	delete(start, "creation_id")
	delete(start, "incarnation")
	delete(start, "managed_role")
}

func FirstInputParams(intent assistantwire.FirstIntent, session string) map[string]any {
	out := map[string]any{"session_id": session, "client_msg_id": intent.ID, "text": intent.Text}
	if len(intent.Images) > 0 {
		out["images"] = intent.Images
	}
	return out
}

type BindingStore interface {
	PrepareTaskSession(context.Context, assistantwire.SessionBinding) error
	UpdateTaskSession(context.Context, assistantwire.SessionBinding, string) error
	PendingTaskSessions(context.Context, int) ([]assistantwire.SessionBinding, error)
}

type preparedCatalogKey struct{}

// WithPreparedCatalog attests discovery for a saved launch. It is used only
// by the listing entry point; calls resolve authority from the current to-do.
func WithPreparedCatalog(ctx context.Context, store any, machine, session string) (context.Context, error) {
	reader, ok := store.(interface {
		HasPreparedSupervisor(context.Context, string, string) (bool, error)
	})
	if !ok || session == "" {
		return ctx, nil
	}
	prepared, err := reader.HasPreparedSupervisor(ctx, machine, session)
	if prepared {
		ctx = context.WithValue(ctx, preparedCatalogKey{}, true)
	}
	return ctx, err
}

func PreparedCatalog(ctx context.Context) bool {
	return ctx.Value(preparedCatalogKey{}) == true
}

// FirstDelivery persists the readiness proof before dispatch, and records an
// accepted receipt only after the idempotent device send confirms success.
func FirstDelivery(ctx context.Context, b *assistantwire.SessionBinding, session string, store BindingStore, prove func(context.Context, *assistantwire.SessionBinding) error, send func(context.Context, string, map[string]any) error) error {
	if b == nil {
		return nil
	}
	method := assistantwire.DeviceSessionSend
	if store != nil {
		next := *b
		next.NativeID, next.State = session, assistantwire.SessionReady
		if err := prove(ctx, &next); err != nil {
			return err
		}
		if err := store.UpdateTaskSession(ctx, next, b.State); err != nil {
			return err
		}
		*b = next
		method = assistantwire.DeviceSessionSendOnce
	}
	if err := send(ctx, method, FirstInputParams(b.Intent, session)); err != nil {
		return err
	}
	if store == nil {
		return nil
	}
	b.State = assistantwire.SessionAccepted
	return store.UpdateTaskSession(ctx, *b, assistantwire.SessionReady)
}

// InterruptedAgent is the agent among agents whose turn was cut off (a turn error) latest; none when no turn was.
func InterruptedAgent(agents []proto.Session) proto.Session {
	var cut proto.Session
	for _, c := range agents {
		if c.TurnError != "" && (cut.SessionID == "" || c.UpdatedAt.After(cut.UpdatedAt)) {
			cut = c
		}
	}
	return cut
}

// ConfirmPreparedSpec records native readback for the selected revision.
// An explicit model or effort must hold before the first input is admitted.
func ConfirmPreparedSpec(binding *assistantwire.SessionBinding, observed assistantwire.PrepareToolsResult) error {
	if observed.Reachable == "" {
		return errors.New("supervisor catalog readiness was not confirmed")
	}
	spec := &binding.Spec
	if spec.ModelID != "" && spec.ModelID != observed.Model ||
		spec.Effort != "" && spec.Effort != "auto" && spec.Effort != observed.Effort {
		return fmt.Errorf("model settings mismatch: wanted %q / %q; the native session reported %q / %q",
			spec.ModelID, spec.Effort, observed.Model, observed.Effort)
	}
	binding.Reachable = observed.Reachable
	spec.ModelID, spec.ProviderVariant, spec.Effort, spec.Provenance = observed.Model, observed.Model, observed.Effort, "native"
	return nil
}

// ContinueTakenUp: agent c (the node's row, or the lists') is no longer at cut, the turn "Continue" was sent for, as identified by the earlier row. The hub's own word on a turn with no output (silent_turns.go) is not on the node's row: that turn
// is over once the verdict no longer holds for c (rowAt.holds, the very check that shows it), so the guard is never let
// go while the verdict still shows. Otherwise the error that cut it off is gone: Claude Code's is its last words, a
// Codex turn's the node's own TurnError (#2185).
func ContinueTakenUp(c, cut proto.Session, silentRowMatches bool) bool {
	if proto.SilentTurnKind(cut.TurnErrorKind) {
		return !silentRowMatches
	}
	return strings.TrimSpace(c.LastText) != cut.TurnError && c.TurnError != cut.TurnError
}

// ConfirmLegacyCatalog checks the native phase and model from a driver that
// advertises start and resume but predates the explicit tool readiness probe.
func ConfirmLegacyCatalog(binding *assistantwire.SessionBinding, row proto.Session, found bool) error {
	if !found || row.StartPhase() != proto.StartToolsReady {
		return errors.New("the session driver has not finished starting its tool transport")
	}
	return ConfirmPreparedSpec(binding, assistantwire.PrepareToolsResult{Reachable: "mcp", Model: row.Model, Effort: row.Effort})
}

// ActivatePreparedBinding verifies tools and the actual execution pair.
// Reconcile one known mismatch before the first business input.
func ActivatePreparedBinding(ctx context.Context, driver AgentDriver, b *assistantwire.SessionBinding, request assistantwire.PrepareToolsRequest) error {
	observed, err := driver.ActivateTools(ctx, request)
	if err != nil {
		return err
	}
	if err := ConfirmPreparedSpec(b, observed); err == nil {
		return nil
	}
	session, err := driver.ApplyModel(ctx, b.NativeID, b.Spec)
	if err != nil {
		return err
	}
	observed.Model, observed.Effort = session.Model, session.Effort
	return ConfirmPreparedSpec(b, observed)
}
