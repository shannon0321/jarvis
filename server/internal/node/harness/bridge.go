// Package harness is the CLI capture boundary. Managed adapters decode native
// events and assign stable item cursors. Bridge Hooks project events and catalogs. Conversation readers recover native
// history and supply fields outside the live protocol, such as Antigravity's exported media and tool results.
// The Node owns cursor continuity, managers own durable history, and the Hub
// carries the same item, text, and lifecycle channels to every client.
package harness

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/assistantskills"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/node/harness/slashcommands"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// CatalogHook returns a projection without modifying the adapter's cached input.
type CatalogHook[T any] func(context.Context, T) (T, error)

type SlashProjection struct {
	Catalog  proto.SlashCommandCatalog
	Headless bool
	Disabled bool
}

type BridgeHooks struct {
	Commands      slashcommands.Adapter
	PriorityInput bool
	Models        []CatalogHook[proto.LauncherModels]
	Slash         []CatalogHook[SlashProjection]
	Session       func(*proto.Session)
	Managed       ManagedRoleHooks
	Context       ContextHooks
	Lifecycle     harnesspolicy.Lifecycle
}

// ManagedRoleHooks connects the shared role lifecycle to native startup and
// catalog readiness. Profiles of one engine use the same hooks.
type ManagedRoleHooks struct {
	IDPrefix string
	Ready    func(context.Context, assistantwire.PrepareToolsRequest) (assistantwire.PrepareToolsResult, error)
}

// Bridge owns a launcher's protocol transformations. Registration order is
// transformation order, and the next stage sees only the preceding output.
type Bridge struct{ hooks BridgeHooks }

func NewBridge(hooks BridgeHooks) Bridge {
	hooks.Models = slices.Clone(hooks.Models)
	hooks.Slash = slices.Clone(hooks.Slash)
	return Bridge{hooks: hooks}
}

// AcceptsPriorityInput reports whether an adapter interprets the priority hint.
func (b Bridge) AcceptsPriorityInput() bool { return b.hooks.PriorityInput }

func (b Bridge) ManagedCapabilities(c assistantwire.DriverCapabilities) assistantwire.DriverCapabilities {
	if b.hooks.Managed.Ready != nil {
		c.ManagedRoles = []string{assistantwire.ManagedRoleLeader}
		c.ManagedIDPrefix = b.hooks.Managed.IDPrefix
	}
	return c
}

func (b Bridge) PrepareManagedTools(ctx context.Context, raw json.RawMessage) (assistantwire.PrepareToolsResult, error) {
	var request struct {
		assistantwire.PrepareToolsRequest
		OwnershipEpoch *int64 `json:"ownership_epoch"`
	}
	if err := json.Unmarshal(raw, &request); err != nil {
		return assistantwire.PrepareToolsResult{}, err
	}
	ready := b.hooks.Managed.Ready
	if ready == nil || request.Role != "" && request.Role != assistantwire.ManagedRoleLeader {
		return assistantwire.PrepareToolsResult{}, errors.New("the adapter does not support this managed session role")
	}
	return ready(context.WithValue(ctx, toolEpochKey{}, request.OwnershipEpoch), request.PrepareToolsRequest)
}

// ErrUnsupportedDelivery refuses a send that names a way of delivery no driver has.
var ErrUnsupportedDelivery = errors.New("harness operation unsupported")

// SendMethod routes a send that names how it is delivered: one into the running turn goes as a steer, any other (and a
// retry known to be unseen) as it came. It refuses a way nobody has before anything is typed.
func SendMethod(method string, raw json.RawMessage) (string, error) {
	switch method {
	case "session.send", nodeproto.SourceSend, proto.MethodSessionSendUnseen:
	default:
		return method, nil
	}
	var request struct {
		DeliveryMode string `json:"delivery_mode"`
	}
	_ = json.Unmarshal(raw, &request)
	switch request.DeliveryMode {
	case "", "queue":
	case proto.DeliveryModeSteer:
		if method != proto.MethodSessionSendUnseen {
			return proto.MethodSessionSteer, nil
		}
	default:
		return method, ErrUnsupportedDelivery
	}
	return method, nil
}

func (b Bridge) Models(ctx context.Context, catalog proto.LauncherModels) (proto.LauncherModels, error) {
	return applyHooks(ctx, catalog, b.hooks.Models)
}

// SkillContext renders only verified selections for a runtime that takes text blocks.
func SkillContext(items []proto.RuntimeSkill) string {
	entries := make([]prompts.AssistantSelectedSkill, len(items))
	for i, s := range items {
		entries[i] = prompts.AssistantSelectedSkill{Name: s.Name, Path: s.Path, Ref: s.Ref}
	}
	return prompts.RenderAssistantSelectedSkills(entries)
}

// Catalog reads the adapter inventory once, then applies its delivery constraints.
func (b Bridge) Catalog(ctx context.Context, target slashcommands.Target, live proto.RuntimeCatalog, sources slashcommands.Sources) (assistantskills.Catalog, error) {
	out, err := b.hooks.Commands.Discover(ctx, target, live, sources)
	if err != nil {
		return out, err
	}
	menu, err := b.Slash(ctx, SlashProjection{Catalog: proto.SlashCommandCatalog{Commands: out.Commands}, Headless: target.Headless})
	out.Commands = menu.Commands
	return out, err
}

func (b Bridge) Slash(ctx context.Context, input SlashProjection) (proto.SlashCommandCatalog, error) {
	result, err := applyHooks(ctx, input, b.hooks.Slash)
	return result.Catalog, err
}

func applyHooks[T any, H ~func(context.Context, T) (T, error)](ctx context.Context, value T, hooks []H) (T, error) {
	for _, hook := range hooks {
		next, err := hook(ctx, value)
		if err != nil {
			var zero T
			return zero, err
		}
		value = next
	}
	return value, nil
}

type toolEpochKey struct{}

// ToolOwnershipEpoch is the native session fence, separate from catalog revision.
func ToolOwnershipEpoch(ctx context.Context) *int64 {
	epoch, _ := ctx.Value(toolEpochKey{}).(*int64)
	return epoch
}
