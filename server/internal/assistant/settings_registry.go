package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/recovery"
	"github.com/shannon0321/jarvis/server/internal/assistant/replylang"
	"github.com/shannon0321/jarvis/server/internal/assistant/saved"
	"github.com/shannon0321/jarvis/server/internal/assistant/settings"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/idlereap"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// The table behind most of persona_settings' assistant keys: one settings.Field per key describes its value,
// validation and storage. ownSetting registers the field with the tool and its localized change summary.

func (s *Service) ownSetting(field settings.Field) ownSetting {
	return ownSetting{
		Setting: field.Definition(), get: field.Read, cardTitle: field.Title, noCurrent: field.Slow, meta: field.Described(),
		set: func(ctx context.Context, raw json.RawMessage) (*ownChange, error) {
			c, err := field.Prepare(ctx, raw)
			if err != nil {
				return nil, err
			}
			return &ownChange{summary: c.Summary, cardText: c.Card, apply: c.Apply}, nil
		},
	}
}

func refOf[T any](v T) *T { return &v }

// profileWrite saves into Settings and tells the apps.
func (s *Service) profileWrite(put func(v *Settings, val any)) func(context.Context, any) error {
	return func(ctx context.Context, val any) error {
		if _, err := s.updateSettings(ctx, func(v *Settings) error { put(v, val); return nil }); err != nil {
			return err
		}
		s.settingsChanged(ctx)
		return nil
	}
}

func (s *Service) fromSettings(read func(v Settings) any) func(context.Context) (any, error) {
	return func(ctx context.Context) (any, error) { return read(s.settings(ctx)), nil }
}

// registrySettings are the registry's settings as the tool offers them.
func (s *Service) registrySettings() []ownSetting {
	var out []ownSetting
	for _, fields := range [][]settings.Field{s.profileFields(), s.triageFields()} {
		for _, f := range fields {
			out = append(out, s.ownSetting(f))
		}
	}
	for _, u := range s.uiPrefs.Settings() { // the browser preferences every app follows (uiprefs)
		out = append(out, s.ownSetting(settings.Field{Key: u.Key, About: u.About, Kind: settings.JSON, Value: u.Value, Decode: u.Decode,
			Get: u.Get, Write: u.Write, Titled: u.Title, Meta: settings.Meta{Risk: settings.RiskNormal, Applies: u.Applies, Schema: u.Schema}}))
	}
	return append(out, s.savedPromptsSetting())
}

// profileFields are the assistant's profile settings (GET / PUT /api/v1/assistant) that persona_settings did not
// have: each reads the value in effect and writes the saved field, as the route does.
func (s *Service) profileFields() []settings.Field {
	return []settings.Field{
		{Key: "assistant.closed_todo_idle_close_minutes", Kind: settings.Int, Min: 0, Max: idlereap.MaxClosedTodoMinutes,
			About: "minutes of inactivity before stopping Agents of all closed to-dos (0 disables, unset covers only conversation-created to-dos)",
			Get: s.fromSettings(func(v Settings) any {
				if v.ClosedTodoIdleCloseMinutes == nil {
					return nil
				}
				return *v.ClosedTodoIdleCloseMinutes
			}),
			Write: s.profileWrite(func(v *Settings, val any) { v.ClosedTodoIdleCloseMinutes = refOf(val.(int)) })},
		{Key: "assistant.idle_close_hours", Kind: settings.Int, Min: 0, Max: maxIdleCloseHours, About: "hours an Agent Persona started may sit idle with nothing going on before it is closed; " +
			"0 turns this off, 12 by default",
			Get: func(ctx context.Context) (any, error) { return int(s.settings(ctx).idleCloseAfter() / time.Hour), nil }, Write: s.profileWrite(func(v *Settings, val any) { v.IdleCloseHours = refOf(val.(int)) })},
		{Key: "assistant.archive_closed_days", Kind: settings.Int, Min: 0, Max: maxArchiveClosedDays, About: "days a closed Agent session sits idle, on no to-do or only on done ones, before it is archived by itself; " +
			"0 turns this off, 3 by default",
			Get: func(ctx context.Context) (any, error) {
				return int(s.settings(ctx).archiveClosedAfter() / (24 * time.Hour)), nil
			}, Write: s.profileWrite(func(v *Settings, val any) { v.ArchiveClosedDays = refOf(val.(int)) })},
		{Key: "assistant.inbox_post", Kind: settings.Bool, About: "on (the default): the assistant may put a conversation into the Inbox (a task's put-it-in-the-Inbox-when-done); a row still comes only from a task the user set",
			Get: func(ctx context.Context) (any, error) { return s.inboxPostOn(ctx), nil }, Write: s.profileWrite(func(v *Settings, val any) { v.InboxPost = refOf(val.(bool)) })},
		{Key: "assistant.reply_language", Kind: settings.Enum, Enum: append([]string{""}, replylang.Choices...), Value: `"English", "Simplified Chinese", or "" for the interface language`,
			About: "the language every model Persona runs answers and writes in (main conversation, summaries, Agents' replies and close-outs); empty follows the interface language. Rewrites the rule files like About me; what the user reads in the app keeps the interface language",
			Get:   s.fromSettings(func(v Settings) any { return v.ReplyLanguage }), Write: s.profileWrite(func(v *Settings, val any) { v.ReplyLanguage = val.(string) })},
		s.machineField(),
		s.machineExecField(), // machine_exec.go
		s.ownerNameField(),
	}
}

// ownerNameField is assistant.owner_name, what the owner is called: saved with the Names page's checks.
func (s *Service) ownerNameField() settings.Field {
	return settings.Field{Key: "assistant.owner_name", Kind: settings.JSON, About: prompts.RenderNameSetting(true), Value: "a name",
		Decode: func(raw json.RawMessage) (any, error) {
			var val string
			if err := json.Unmarshal(raw, &val); err != nil {
				return nil, errors.New("value must be a name")
			}
			name, err := identity.Name(val)
			var refused *identity.NameError
			if errors.As(err, &refused) && refused.Code == identity.CodeReservedName {
				return nil, fmt.Errorf("%q is the app's own name, not the owner's: ask what to call them", refused.Name)
			}
			return name, err
		},
		Get: func(ctx context.Context) (any, error) {
			o, err := s.owner.Now(ctx)
			return o.Name, err
		},
		Write: func(ctx context.Context, val any) error {
			_, err := s.owner.Set(ctx, assistantwire.OwnerPut{Name: refOf(val.(string))})
			return err
		},
		Meta: settings.Meta{Applies: "at once, in every app", Schema: json.RawMessage(`{"type":"string","minLength":1,"maxLength":40}`),
			Raw: func(ctx context.Context) (json.RawMessage, error) {
				o, err := s.owner.Now(ctx)
				if err != nil || o.Name == "" {
					return nil, err // nothing to revert to
				}
				return json.Marshal(o.Name)
			}}}
}

// machineField is where the main chat runs: the computer its conversations start on (the launcher is assistant.launcher).
func (s *Service) machineField() settings.Field {
	return settings.Field{Key: "assistant.machine", Kind: settings.String, About: "the computer (machine id, from the Devices list) the assistant's conversations run on; " +
		"new conversations start there. A computer the user set aside for work cannot be chosen",
		Value: "a machine id",
		Check: func(ctx context.Context, val any) error {
			id := val.(string)
			if _, ok := s.device(ctx, id); !ok {
				return errors.New("unknown machine")
			}
			if s.isWorkMachine(id) {
				return i18n.Err("assistant-start.work_machine")
			}
			return nil
		},
		Get:  s.fromSettings(func(v Settings) any { return v.MachineID }),
		Meta: settings.Meta{Risk: settings.RiskSelf, Applies: recovery.Applies, Preflight: recovery.PreflightMachine},
		Write: func(ctx context.Context, val any) error { // checked live first, then on probation (recovery)
			id := val.(string)
			save := func(ctx context.Context) error { return s.setMachine(ctx, id) }
			return s.recovery.Change(ctx, "assistant.machine", recovery.Target{MachineID: id}, save)
		}}
}

// setMachine saves id as the computer the assistant's conversations start on; the main conversation keeps its route.
func (s *Service) setMachine(ctx context.Context, id string) error {
	before := s.settings(ctx)
	mainMachine := s.confirmedMainMachine(ctx, before)
	if mainMachine == "" && before.Main != "" {
		mainMachine = before.MachineID // keep the legacy route while its inventory is missing
	}
	return s.profileWrite(func(v *Settings, _ any) {
		v.MachineID = id
		if v.Main == before.Main && v.MainMachineID == "" {
			v.MainMachineID = mainMachine
		}
	})(ctx, id)
}

// triageFields are the session triage's and close-out's switches (GET / PUT /api/v1/agents/triage): each key changes one,
// the rest stay as saved.
func (s *Service) triageFields() []settings.Field {
	field := func(name, about string, kind settings.Kind, get func(TriageSwitches) any, put func(*TriageSwitches, any)) settings.Field {
		f := settings.Field{Key: "agents.triage." + name, Kind: kind, About: about,
			Get: func(ctx context.Context) (any, error) {
				sw, err := s.readTriageSwitches(ctx)
				if err != nil {
					return nil, err
				}
				return get(sw), nil
			},
			Write: func(ctx context.Context, val any) error {
				sw, err := s.readTriageSwitches(ctx)
				if err != nil {
					return err
				}
				put(&sw, val)
				return s.putTriageSwitches(ctx, sw)
			}}
		if kind == settings.Int {
			f.Min, f.Max = 0, 10080
		}
		return f
	}
	b := func(get func(TriageSwitches) bool, put func(*TriageSwitches, bool)) (func(TriageSwitches) any, func(*TriageSwitches, any)) {
		return func(sw TriageSwitches) any { return get(sw) }, func(sw *TriageSwitches, v any) { put(sw, v.(bool)) }
	}
	var out []settings.Field
	add := func(name, about string, get func(TriageSwitches) bool, put func(*TriageSwitches, bool)) {
		g, p := b(get, put)
		out = append(out, field(name, about, settings.Bool, g, p))
	}
	add("enabled", "off (the default): on, Persona tracks stopped Agent turns with deterministic rules (errors, quota resets, and tool loops); zero model calls",
		func(sw TriageSwitches) bool { return sw.Enabled }, func(sw *TriageSwitches, v bool) { sw.Enabled = v })
	add("wake", "off (the default): on, Persona wakes an Agent whose wait should be over (needs agents.triage.enabled)",
		func(sw TriageSwitches) bool { return sw.Wake }, func(sw *TriageSwitches, v bool) { sw.Wake = v })
	add("decide", "off (the default): on, Persona makes a card for what the user is to decide (needs agents.triage.enabled)",
		func(sw TriageSwitches) bool { return sw.Decide }, func(sw *TriageSwitches, v bool) { sw.Decide = v })
	add("reply_reminder", "on (the default): push once when an Agent the user looked at still waits for their answer; rules only, no model calls",
		func(sw TriageSwitches) bool { return sw.ReplyReminder == nil || *sw.ReplyReminder }, func(sw *TriageSwitches, v bool) { sw.ReplyReminder = refOf(v) })
	n := field("reply_reminder_minutes", "minutes since the user looked before agents.triage.reply_reminder pushes; 30 by default (0 puts it back to that)", settings.Int,
		func(sw TriageSwitches) any {
			if sw.ReplyReminderMinutes == 0 {
				return 30
			}
			return sw.ReplyReminderMinutes
		}, func(sw *TriageSwitches, v any) { sw.ReplyReminderMinutes = v.(int) })
	return append(out, n)
}

// savedPromptsSetting is the user's own "/" prompts (Settings › Saved Prompts used to edit them): get lists them, add
// saves one, set changes one by id, remove deletes one by id.
func (s *Service) savedPromptsSetting() ownSetting {
	const savedPromptsKey = "assistant.saved_prompts"
	list := func(ctx context.Context) ([]saved.Prompt, error) { return s.savedPrompts.List(ctx) }
	byID := func(ctx context.Context, id string) (saved.Prompt, error) {
		prompts, err := list(ctx)
		if err != nil {
			return saved.Prompt{}, err
		}
		i := slices.IndexFunc(prompts, func(p saved.Prompt) bool { return p.ID == id })
		if i < 0 {
			return saved.Prompt{}, fmt.Errorf("no saved prompt %q (get lists them)", id)
		}
		return prompts[i], nil
	}
	read := func(raw json.RawMessage, withID bool) (id, name, text string, err error) {
		var in struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Text string `json:"text"`
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err = dec.Decode(&in); err != nil {
			return "", "", "", errors.New(`value must be {"name": "word", "text": "what it types"}` + map[bool]string{true: ` with the prompt's "id"`}[withID])
		}
		if withID && in.ID == "" {
			return "", "", "", errors.New(`value needs the prompt's "id" (get lists them)`)
		}
		p, err := saved.Check(in.Name, in.Text)
		return in.ID, p.Name, p.Text, err
	}
	cardText := func(k string, args i18n.Args) func(l i18n.Lang) string {
		return func(l i18n.Lang) string { return i18n.T(l, "assistant-settings_registry."+k, args) }
	}
	return ownSetting{
		Setting: Setting{Key: savedPromptsKey, Title: "Saved prompts", Actions: []string{"get", "add", "set", "remove"},
			About: "the user's own “/” prompts: the instructions they send again and again; every chat's “/” list offers them after the built-in commands " +
				"and picking one fills the composer, it never sends. Names are one word (letters, digits, - _ .), at most 32 characters; text at most 8000; at most 100 prompts",
			Value: `add: {"name", "text"}; set: {"id", "name", "text"} changes one; remove: the prompt's id (from get)`},
		cardTitle: func(l i18n.Lang) string {
			return i18n.T(l, "assistant-settings_registry.title_assistant_saved_prompts")
		},
		get: func(ctx context.Context) (string, error) {
			prompts, err := list(ctx)
			if err != nil {
				return "", err
			}
			if len(prompts) == 0 {
				return settings.OrNone(""), nil
			}
			var b strings.Builder
			for _, p := range prompts {
				fmt.Fprintf(&b, "- %s /%s: %s\n", p.ID, p.Name, clip(oneLine(p.Text), 200))
			}
			return b.String(), nil
		},
		set: func(ctx context.Context, raw json.RawMessage) (*ownChange, error) {
			id, name, text, err := read(raw, true)
			if err != nil {
				return nil, err
			}
			old, err := byID(ctx, id)
			if err != nil {
				return nil, err
			}
			if old.Name == name && old.Text == text {
				return &ownChange{summary: "the saved prompt is unchanged"}, nil
			}
			return &ownChange{cardText: func(l i18n.Lang) string {
				return i18n.T(l, "assistant-settings_registry.prompt_set", i18n.Args{"name": name, "before": clipped(l, old.Text), "after": clipped(l, text)})
			}, apply: func(ctx context.Context) (string, error) {
				if _, err := s.savedPrompts.Update(ctx, id, name, text); err != nil {
					return "", err
				}
				return "Saved prompt /" + name + " changed.", nil
			}}, nil
		},
		change: func(ctx context.Context, action string, raw json.RawMessage) (*ownChange, error) {
			switch action {
			case "add":
				_, name, text, err := read(raw, false)
				if err != nil {
					return nil, err
				}
				prompts, err := list(ctx)
				if err != nil {
					return nil, err
				}
				if slices.ContainsFunc(prompts, func(p saved.Prompt) bool { return strings.EqualFold(p.Name, name) }) {
					return nil, fmt.Errorf("a saved prompt named /%s exists (set changes it)", name)
				}
				return &ownChange{cardText: func(l i18n.Lang) string {
					return i18n.T(l, "assistant-settings_registry.prompt_add", i18n.Args{"name": name, "text": clipped(l, text)})
				}, apply: func(ctx context.Context) (string, error) {
					if _, err := s.savedPrompts.Add(ctx, name, text); err != nil {
						return "", err
					}
					return "Saved prompt /" + name + " added.", nil
				}}, nil
			case "remove":
				var id string
				if err := json.Unmarshal(raw, &id); err != nil || id == "" {
					return nil, errors.New("remove takes the prompt's id (get lists them)")
				}
				old, err := byID(ctx, id)
				if err != nil {
					return nil, err
				}
				return &ownChange{cardText: cardText("prompt_remove", i18n.Args{"name": old.Name}), apply: func(ctx context.Context) (string, error) {
					if err := s.savedPrompts.Delete(ctx, id); err != nil {
						return "", err
					}
					return "Saved prompt /" + old.Name + " removed.", nil
				}}, nil
			}
			return nil, fmt.Errorf("%s does not take %q", savedPromptsKey, action)
		},
	}
}
