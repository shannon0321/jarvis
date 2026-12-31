package selfsettings

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// machines.name and machines.manager: a computer's name, as its page in the apps renames it, and which manager carries
// it, as Settings › Managers moves it. Both go through the hub's own operations (Fleet), which hold a value to the
// routes' checks. The Manager authorizes a move directly or collects the owner's decision.

// Machine is one of this hub's own computers the user confirmed, with the manager that carries it ("" not known).
type Machine struct {
	ID, Name, Manager string
}

// Manager is an installed manager of the roster.
type Manager struct {
	ID, Name string
	Online   bool
}

// Fleet is what the computer keys need of the hub.
type Fleet struct {
	Machines func() []Machine
	Managers func(context.Context) ([]Manager, error)
	// Rename gives a computer a name as PUT /api/v1/machines/{id}/name does and says the name it has now.
	Rename func(ctx context.Context, id, name string) (string, error)
	// Move hands a computer to a manager as POST /api/v1/managers/{id}/machines does.
	Move func(ctx context.Context, id, manager string) error
}

func machText(l i18n.Lang, name string, args ...i18n.Args) string {
	return i18n.T(l, "hub-self_settings_machines."+name, args...)
}

func (f Fleet) machine(id string) (Machine, bool) {
	for _, m := range f.Machines() {
		if m.ID == id {
			return m, true
		}
	}
	return Machine{}, false
}

const nameSchema = `{"type":"object","additionalProperties":false,"required":["machine_id","name"],"properties":{` +
	`"machine_id":{"type":"string","minLength":1},` +
	`"name":{"type":"string","maxLength":40,"description":"no line breaks or control characters; empty: the computer's id"}}}`

// Name is machines.name.
func (f Fleet) Name(l i18n.Lang) Setting {
	return Setting{Key: "machines.name", Title: machText(l, "title_machines_name"),
		About: "a computer's name, as its page in the apps renames it: every app and its manager show it at once, with no restart. " +
			"Its id never changes, nor anything kept of it. get lists this hub's confirmed computers with their names",
		Value: `{"machine_id": from get, "name": the new name, at most 40 characters ("" gives it its id again)}`,
		Risk:  RiskNormal, Applies: "at once, in every app and on its manager, with no restart or reconnect",
		Schema: json.RawMessage(nameSchema),
		Get: func(context.Context) (string, error) {
			var b strings.Builder
			for _, m := range f.Machines() {
				fmt.Fprintf(&b, "- %s: %s\n", m.ID, m.Name)
			}
			if b.Len() == 0 {
				return "No computers.", nil
			}
			return strings.TrimSuffix(b.String(), "\n"), nil
		},
		Set: func(ctx context.Context, raw json.RawMessage) (*Change, error) {
			var in struct {
				MachineID string  `json:"machine_id"`
				Name      *string `json:"name"`
			}
			if err := strictJSON(raw, &in); err != nil || in.MachineID == "" || in.Name == nil {
				return nil, errors.New(`value must be {"machine_id": from get, "name": the new name ("" gives it its id again)}`)
			}
			m, ok := f.machine(in.MachineID)
			if !ok {
				return nil, fmt.Errorf("no computer %q of this hub (get lists them)", in.MachineID)
			}
			name := strings.TrimSpace(*in.Name)
			if cmp.Or(name, m.ID) == m.Name {
				return &Change{Summary: machText(l, "no_change", i18n.Args{"machine": m.Name})}, nil
			}
			return &Change{Summary: machText(l, "name_change", i18n.Args{"before": m.Name, "after": cmp.Or(name, m.ID)}),
				Apply: func(ctx context.Context, _ map[string]string) (string, error) {
					shown, err := f.Rename(ctx, m.ID, name)
					if err != nil {
						return "", fmt.Errorf("%s was not renamed: %w", m.ID, err)
					}
					return fmt.Sprintf("The computer %s is now named %s.", m.ID, shown), nil
				}}, nil
		}}
}

const managerSchema = `{"type":"object","additionalProperties":false,"required":["machine_id","manager_id"],"properties":{` +
	`"machine_id":{"type":"string","minLength":1},"manager_id":{"type":"string","minLength":1,"description":"an installed manager's id"}}}`

// Manager is machines.manager.
func (f Fleet) Manager(l i18n.Lang) Setting {
	managerName := func(list []Manager, id string) string {
		for _, m := range list {
			if m.ID == id {
				return cmp.Or(m.Name, m.ID)
			}
		}
		return cmp.Or(id, "?")
	}
	return Setting{Key: "machines.manager", Title: machText(l, "title_machines_manager"),
		About: "which manager carries a computer (Settings › Managers): that manager's assistant runs and sees its Agents, the others " +
			"no longer do. Moving it hands it over: the old manager lets it go and the new one connects it. get lists the " +
			"computers with their managers, and the installed managers",
		Value: `{"machine_id": from get, "manager_id": an installed manager's id from get}`,
		Risk:  RiskSensitive, Applies: "once saved, the old manager lets the computer go and the new one " +
			"connects it, and it shows offline until then",
		Schema: json.RawMessage(managerSchema),
		Get: func(ctx context.Context) (string, error) {
			managers, err := f.Managers(ctx)
			if err != nil {
				return "", err
			}
			var b strings.Builder
			b.WriteString("Computers:\n")
			for _, m := range f.Machines() {
				fmt.Fprintf(&b, "- %s (%s): manager %s\n", m.ID, m.Name, cmp.Or(m.Manager, "not known"))
			}
			b.WriteString("Managers:\n")
			for _, m := range managers {
				fmt.Fprintf(&b, "- %s (%s)%s\n", m.ID, m.Name, map[bool]string{true: ", online", false: ", offline"}[m.Online])
			}
			return strings.TrimSuffix(b.String(), "\n"), nil
		},
		Set: func(ctx context.Context, raw json.RawMessage) (*Change, error) {
			var in struct {
				MachineID string `json:"machine_id"`
				ManagerID string `json:"manager_id"`
			}
			if err := strictJSON(raw, &in); err != nil || in.MachineID == "" || in.ManagerID == "" {
				return nil, errors.New(`value must be {"machine_id": from get, "manager_id": an installed manager's id from get}`)
			}
			m, ok := f.machine(in.MachineID)
			if !ok {
				return nil, fmt.Errorf("no computer %q of this hub (get lists them)", in.MachineID)
			}
			managers, err := f.Managers(ctx)
			if err != nil {
				return nil, err
			}
			if !slices.ContainsFunc(managers, func(x Manager) bool { return x.ID == in.ManagerID }) {
				return nil, fmt.Errorf("no installed manager %q (get lists them)", in.ManagerID)
			}
			if m.Manager == "" {
				return nil, errors.New("the hub cannot tell which manager carries it now; try again")
			}
			if m.Manager == in.ManagerID {
				return &Change{Summary: machText(l, "no_change", i18n.Args{"machine": m.Name})}, nil
			}
			to := managerName(managers, in.ManagerID)
			return &Change{Confirm: approval.Settings(ctx) != approval.Direct,
				Summary: machText(l, "manager_change", i18n.Args{"machine": m.Name, "before": managerName(managers, m.Manager), "after": to}),
				Apply: func(ctx context.Context, _ map[string]string) (string, error) {
					if err := f.Move(ctx, m.ID, in.ManagerID); err != nil {
						return "", fmt.Errorf("%s was not moved: %w", m.ID, err)
					}
					return fmt.Sprintf("The computer %s is now carried by %s (%s); it shows offline until that manager connects it.", m.ID, to, in.ManagerID), nil
				}}, nil
		}}
}
