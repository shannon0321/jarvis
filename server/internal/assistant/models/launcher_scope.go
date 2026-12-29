package models

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	ShareAll      = "all"
	ShareSelected = "selected"
	ShareNone     = "none"
)

// StoredLauncher is a provider added in Persona as kept in settings: the key sealed.
type StoredLauncher struct {
	proto.ManagedLauncher
	Speed     string `json:"speed,omitempty"`
	KeySealed string `json:"key_sealed,omitempty"`
	// HeadersSealed: Headers (ANTHROPIC_CUSTOM_HEADERS) sealed like the key; the embedded Headers is never stored.
	HeadersSealed string `json:"headers_sealed,omitempty"`
	EnvSealed     string `json:"env_sealed,omitempty"` // Env (#5953) sealed the same way; Env itself is never stored
	Preset        string `json:"preset,omitempty"`     // the preset (built-in or a plugin's) it was added from
	// DisplayName is what the apps call it (any language, "Zhipu GLM"); Name stays the ASCII id the launch uses.
	DisplayName string `json:"display_name,omitempty"`
	// Share and ScopeMachines are its device scope (models_launchers_scope.go): "all", "selected", "none"; "" is a
	// record from before scopes, every confirmed computer as then.
	Share         string   `json:"share,omitempty"`
	ScopeMachines []string `json:"scope_machines,omitempty"`
	// ViaMachine (kind api): the computer whose node sends this connection's requests (models_via.go); "" the manager.
	ViaMachine string    `json:"via_machine,omitempty"`
	Created    time.Time `json:"created"`
	Updated    time.Time `json:"updated"`
}

// Launcher is the provider as a row of a computer's launcher list.
func (l StoredLauncher) Launcher() proto.Launcher {
	return proto.Launcher{Name: l.Name, BaseURL: l.BaseURL, Model: l.Model, Source: "persona", Agent: l.Agent, AgentType: l.AgentType()}
}

// MachineKey is one computer's own key for a provider, sealed like the provider's.
type MachineKey struct {
	Launcher  string `json:"launcher"`
	Machine   string `json:"machine"`
	KeySealed string `json:"key_sealed"`
}

// EffectiveShare is the provider's scope as it reads: a record from before scopes is every computer.
func (l StoredLauncher) EffectiveShare() string {
	if l.Share == "" {
		return ShareAll
	}
	return l.Share
}

func (l StoredLauncher) EffectiveDelivery() string {
	if l.Delivery == "" {
		return proto.DeliveryPush
	}
	return l.Delivery
}

func (l StoredLauncher) EffectiveOwnService() string {
	if l.OwnService == "" {
		return proto.OwnServiceUse
	}
	return l.OwnService
}

// Revision is what changes when the provider is saved (a key for one computer too: that saves it).
func (l StoredLauncher) Revision() string { return strconv.FormatInt(l.Updated.UnixNano(), 36) }

// ScopeInput are the scope fields of POST / PUT /api/v1/launchers (left out keeps what is stored).
type ScopeInput struct {
	Share         *string            `json:"share"`
	ScopeMachines *[]string          `json:"scope_machines"`
	Delivery      *string            `json:"delivery"`
	OwnService    *string            `json:"own_service"`
	MachineKeys   map[string]*string `json:"machine_keys"` // machine → key; "" (or null) removes it
	// MachineKeyReferences: machine → a reference in place of its key (launcher_secrets.go); "" (or null) removes it.
	MachineKeyReferences map[string]*string `json:"machine_key_references"`
}

var ErrScopeEmpty = i18n.Err("assistant-models_launchers.err_scope_empty")

// ApplyScope writes the scope fields given into l; a new provider (isNew) takes the defaults for what is left out:
// every computer, on demand, skipping computers with their own service unless it is assigned to purposes right away
// or is a direct API connection (picked for what the manager calls itself, not to fill a computer's gap).
func (in ScopeInput) ApplyScope(l *StoredLauncher, isNew, assigned bool) error {
	if isNew {
		l.Share, l.Delivery, l.OwnService = ShareAll, proto.DeliveryOnDemand, proto.OwnServiceSkip
		if assigned || l.Kind == "api" {
			l.OwnService = proto.OwnServiceUse
		}
	}
	explicit := in.Share != nil || in.ScopeMachines != nil || in.Delivery != nil || in.OwnService != nil
	if explicit && l.Share == "" { // a record from before scopes becomes explicit as it read
		l.Share, l.Delivery, l.OwnService = ShareAll, l.EffectiveDelivery(), l.EffectiveOwnService()
	}
	if in.Share != nil {
		l.Share = *in.Share
	}
	if in.ScopeMachines != nil {
		var ids []string
		for _, id := range *in.ScopeMachines {
			if id = strings.TrimSpace(id); id != "" && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		l.ScopeMachines = ids
	}
	if in.Delivery != nil {
		l.Delivery = *in.Delivery
	}
	if in.OwnService != nil {
		l.OwnService = *in.OwnService
	}
	if l.Share == ShareSelected && len(l.ScopeMachines) == 0 {
		return ErrScopeEmpty
	}
	return nil
}

// withMachineKeys is keys with provider name's changes from in sealed in (nil when there are none): keys, and
// references (refs, checked and sealed in sealedRefs by sealKeyReferences).
func UpdateMachineKeys(seal func(string) (string, error), keys []MachineKey, name string, in, refs map[string]*string, sealedRefs map[string]string) ([]MachineKey, bool, error) {
	if len(in) == 0 && len(refs) == 0 {
		return keys, false, nil
	}
	out := slices.Clone(keys)
	drop := func(machine string) {
		out = slices.DeleteFunc(out, func(k MachineKey) bool { return k.Launcher == name && k.Machine == machine })
	}
	for machine, v := range in {
		if !keyGiven(v) && keyGiven(refs[machine]) {
			continue // the reference below takes its place
		}
		drop(machine)
		if !keyGiven(v) {
			continue
		}
		sealed, err := seal(strings.TrimSpace(*v))
		if err != nil {
			return nil, false, err
		}
		out = append(out, MachineKey{Launcher: name, Machine: machine, KeySealed: sealed})
	}
	for machine, v := range refs {
		if keyGiven(in[machine]) {
			continue // check() refused both; a key given wins
		}
		drop(machine)
		if sealed := sealedRefs[machine]; keyGiven(v) && sealed != "" {
			out = append(out, MachineKey{Launcher: name, Machine: machine, KeySealed: sealed})
		}
	}
	return out, true, nil
}

// Check validates Web and settings input against the Manager's device inventory.
func (in ScopeInput) Check(known func(string) bool) error {
	if in.Share != nil && !slices.Contains([]string{ShareAll, ShareSelected, ShareNone}, *in.Share) {
		return i18n.Err("assistant-models_launchers.err_share")
	}
	if in.Delivery != nil && *in.Delivery != proto.DeliveryOnDemand && *in.Delivery != proto.DeliveryPush {
		return i18n.Err("assistant-models_launchers.err_delivery")
	}
	if in.OwnService != nil && *in.OwnService != proto.OwnServiceSkip && *in.OwnService != proto.OwnServiceUse {
		return i18n.Err("assistant-models_launchers.err_own_service_value")
	}
	named := []string{}
	if in.ScopeMachines != nil {
		named = append(named, *in.ScopeMachines...)
	}
	for m := range in.MachineKeys {
		named = append(named, m)
	}
	for m := range in.MachineKeyReferences {
		named = append(named, m)
	}
	for _, id := range named {
		if !known(id) {
			return i18n.Err("assistant-models_launchers.err_scope_unknown_machine", i18n.Args{"machine": strconv.Quote(id)})
		}
	}
	return nil
}
