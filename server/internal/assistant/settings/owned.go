package settings

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	rq "github.com/shannon0321/jarvis/server/internal/resourcequeue"
)

// The settings whose value another part of the manager owns: machines.botmux (the devices), machines.resources (the
// shared resources registry), agents.display (how the apps list Agents) and knowledge.store. Each is read and changed
// through the same call as its app route, so a change from a conversation meets the route's checks.

// BotmuxSwitch is the devices' switch "Also show botmux sessions" of each computer (PUT /api/v1/machines/{mid}/botmux).
type BotmuxSwitch interface {
	// Botmux is the switch in force on machine; ok is false for a computer that is not this manager's.
	Botmux(ctx context.Context, machine string) (on, ok bool)
	SetBotmux(ctx context.Context, machine string, on bool) error
}

// Resources reads and saves the shared resources registry (GET / PUT /api/v1/resources).
type Resources struct {
	Read  func(context.Context) ([]rq.Definition, error)
	Write func(context.Context, []rq.Definition) error
}

// AgentsDisplay is how the apps list Agents (GET / PUT /api/v1/agents/display-settings).
type AgentsDisplay interface {
	Read(context.Context) (assistantwire.AgentsDisplay, error)
	Put(context.Context, assistantwire.AgentsDisplayPut) (assistantwire.AgentsDisplay, error)
}

// KnowledgeStore is the manager's knowledge store (GET / PUT /api/v1/assistant/knowledge/store).
type KnowledgeStore interface {
	// StatusText is its status without the checkout's place or the remote's address.
	StatusText(context.Context) (string, error)
	// DecodeConfig reads a configuration as the route does, refusing what Configure would refuse before it starts.
	DecodeConfig(json.RawMessage) (assistantwire.KnowledgeStoreConfig, error)
	Configure(context.Context, assistantwire.KnowledgeStoreConfig) error
}

// Owned are those settings' owners; one left out has no key.
type Owned struct {
	Machines  func(context.Context) []assistantwire.Device // the computers with their names, for machines.botmux
	Botmux    BotmuxSwitch
	Resources Resources
	Display   AgentsDisplay
	Knowledge KnowledgeStore
}

// Entries are the keys of the owners given.
func (o Owned) Entries() []Entry {
	var out []Entry
	if o.Botmux != nil && o.Machines != nil {
		out = append(out, o.botmux())
	}
	if o.Resources.Read != nil && o.Resources.Write != nil {
		out = append(out, o.resources())
	}
	if o.Display != nil {
		out = append(out, o.display())
	}
	if o.Knowledge != nil {
		out = append(out, o.knowledge())
	}
	return out
}

// ownedEntry is key's entry, titled by i18n key title; prepare gets the actions besides get.
func ownedEntry(key, title, about, value string, actions []string, meta Meta, get func(context.Context) (string, error),
	prepare func(context.Context, string, json.RawMessage) (*Change, error)) Entry {
	titled := func(l i18n.Lang) string { return i18n.T(l, title) }
	return Entry{Setting: assistantwire.Setting{Key: key, Title: titled(i18n.Default), About: about, Value: value, Actions: actions},
		Title: titled, Get: get, Meta: meta, Prepare: func(ctx context.Context, action string, raw json.RawMessage) (*Change, error) {
			if action == "get" || !strings.Contains(" "+strings.Join(actions, " ")+" ", " "+action+" ") {
				return nil, fmt.Errorf("%s does not take %q (it takes %s)", key, action, strings.Join(actions, ", "))
			}
			return prepare(ctx, action, raw)
		}}
}

// strictJSON decodes raw, one JSON value, into v, refusing fields v does not have.
func strictJSON(raw json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("more than one JSON value")
	}
	return nil
}

func onOff(l i18n.Lang, on bool) string {
	if on {
		return i18n.T(l, "assistant-settings_registry.on")
	}
	return i18n.T(l, "assistant-settings_registry.off")
}

// lines is a card of one line per change.
func lines(each []func(i18n.Lang) string) func(i18n.Lang) string {
	return func(l i18n.Lang) string {
		out := make([]string, 0, len(each))
		for _, f := range each {
			out = append(out, f(l))
		}
		return strings.Join(out, "\n")
	}
}

// ---- machines.botmux ----

type botmuxRow struct {
	MachineID string `json:"machine_id"`
	On        *bool  `json:"on"`
	name      string
}

const botmuxSchema = `{"oneOf":[{"$ref":"#/$defs/switch"},{"type":"array","minItems":1,"items":{"$ref":"#/$defs/switch"}}],` +
	`"$defs":{"switch":{"type":"object","additionalProperties":false,"required":["machine_id","on"],` +
	`"properties":{"machine_id":{"type":"string","minLength":1},"on":{"type":"boolean"}}}}}`

// botmux is machines.botmux: per computer of this manager, whether its Agents list shows botmux's sessions too.
func (o Owned) botmux() Entry {
	read := func(ctx context.Context) []botmuxRow {
		rows := []botmuxRow{}
		for _, d := range o.Machines(ctx) {
			if on, ok := o.Botmux.Botmux(ctx, d.ID); ok {
				rows = append(rows, botmuxRow{MachineID: d.ID, On: &on, name: cmp.Or(d.Name, d.ID)})
			}
		}
		return rows
	}
	get := func(ctx context.Context) (string, error) {
		var b strings.Builder
		for _, r := range read(ctx) {
			fmt.Fprintf(&b, "- %s (%s): %s\n", r.MachineID, r.name, map[bool]string{true: "on", false: "off"}[*r.On])
		}
		if b.Len() == 0 {
			return "No computers of this manager.", nil
		}
		return strings.TrimSuffix(b.String(), "\n"), nil
	}
	meta := Meta{Applies: "at once: the computer's node lists or drops botmux's sessions now, or when it next connects",
		Preflight: "each machine_id is one of this manager's computers and on is true or false; nothing else is taken",
		Schema:    json.RawMessage(botmuxSchema),
		Raw:       func(ctx context.Context) (json.RawMessage, error) { return json.Marshal(read(ctx)) }}
	return ownedEntry("machines.botmux", "assistant-settings_owned.title_machines_botmux",
		"per computer of this manager, whether its Agents list shows botmux's sessions as well (the switch \"Also show botmux "+
			"sessions\" on the computer's page; off also stops running botmux there). A computer's own choice wins over "+
			"hub.json's machines[].botmux, the default. get lists the computers with theirs",
		`{"machine_id": from get, "on": true or false}, or a list of them`, []string{"get", "set"}, meta, get,
		func(ctx context.Context, _ string, raw json.RawMessage) (*Change, error) {
			var want []botmuxRow
			if t := bytes.TrimSpace(raw); len(t) > 0 && t[0] == '[' {
				if err := strictJSON(raw, &want); err != nil {
					return nil, fmt.Errorf(`value must be {"machine_id", "on"} or a list of them: %v`, err)
				}
			} else {
				var one botmuxRow
				if err := strictJSON(raw, &one); err != nil {
					return nil, fmt.Errorf(`value must be {"machine_id", "on"} or a list of them: %v`, err)
				}
				want = []botmuxRow{one}
			}
			now := map[string]botmuxRow{}
			for _, r := range read(ctx) {
				now[r.MachineID] = r
			}
			seen := map[string]bool{}
			var changes []botmuxRow
			for _, w := range want {
				was, ok := now[w.MachineID]
				switch {
				case w.MachineID == "" || w.On == nil:
					return nil, errors.New(`each value needs "machine_id" and "on" (true or false)`)
				case !ok:
					return nil, fmt.Errorf("no computer %q of this manager (get lists them)", w.MachineID)
				case seen[w.MachineID]:
					return nil, fmt.Errorf("%s is named twice", w.MachineID)
				}
				seen[w.MachineID] = true
				if *w.On != *was.On {
					w.name = was.name
					changes = append(changes, w)
				}
			}
			if len(changes) == 0 {
				return &Change{Summary: "machines.botmux is unchanged"}, nil
			}
			card := make([]func(i18n.Lang) string, 0, len(changes))
			for _, c := range changes {
				card = append(card, func(l i18n.Lang) string {
					return i18n.T(l, "assistant-settings_owned.botmux_change", i18n.Args{"machine": c.name, "before": onOff(l, !*c.On), "after": onOff(l, *c.On)})
				})
			}
			return &Change{Card: lines(card), Apply: func(ctx context.Context) (string, error) {
				done := make([]string, 0, len(changes))
				for _, c := range changes {
					if err := o.Botmux.SetBotmux(ctx, c.MachineID, *c.On); err != nil {
						return "", fmt.Errorf("botmux on %s was not switched (%s done before it): %w", c.MachineID, orNothing(done), err)
					}
					done = append(done, fmt.Sprintf("%s %s", c.MachineID, map[bool]string{true: "on", false: "off"}[*c.On]))
				}
				return "Botmux sessions switched: " + strings.Join(done, ", ") + ".", nil
			}}, nil
		})
}

func orNothing(s []string) string {
	if len(s) == 0 {
		return "nothing"
	}
	return strings.Join(s, ", ")
}

// ---- agents.display ----

type displayValue struct {
	ShowBotmux      *bool `json:"show_botmux"`
	UseHerdrTabName *bool `json:"use_herdr_tab_name"`
}

const displaySchema = `{"type":"object","additionalProperties":false,"minProperties":1,` +
	`"properties":{"show_botmux":{"type":"boolean"},"use_herdr_tab_name":{"type":"boolean"}}}`

// display is agents.display: how the apps list Agents, as the Agents page's display options set it.
func (o Owned) display() Entry {
	read := func(ctx context.Context) (displayValue, error) {
		d, err := o.Display.Read(ctx)
		return displayValue{ShowBotmux: &d.ShowBotmux, UseHerdrTabName: &d.UseHerdrTabName}, err
	}
	get := func(ctx context.Context) (string, error) {
		v, err := read(ctx)
		if err != nil {
			return "", err
		}
		raw, err := json.Marshal(v)
		return string(raw), err
	}
	meta := Meta{Applies: "at once, for every app of this manager; an open app shows it from its next read of the Agents list",
		Preflight: "only show_botmux and use_herdr_tab_name, each true or false",
		Schema:    json.RawMessage(displaySchema),
		Raw: func(ctx context.Context) (json.RawMessage, error) {
			v, err := read(ctx)
			if err != nil {
				return nil, err
			}
			return json.Marshal(v)
		}}
	return ownedEntry("agents.display", "assistant-settings_owned.title_agents_display",
		"how the apps list Agents: show_botmux (on by default) lists botmux's sessions with the others; use_herdr_tab_name "+
			"(off by default) names a session in a herdr tab after the tab. Display only: what runs and each computer's own "+
			"list are unchanged (machines.botmux is a computer's own switch)",
		`{"show_botmux"?: true or false, "use_herdr_tab_name"?: true or false}: only the fields to change`,
		[]string{"get", "set"}, meta, get,
		func(ctx context.Context, _ string, raw json.RawMessage) (*Change, error) {
			var in displayValue
			if err := strictJSON(raw, &in); err != nil || in.ShowBotmux == nil && in.UseHerdrTabName == nil {
				return nil, errors.New(`value must be {"show_botmux"?: true or false, "use_herdr_tab_name"?: true or false} with at least one of them`)
			}
			now, err := read(ctx)
			if err != nil {
				return nil, err
			}
			var puts []assistantwire.AgentsDisplayPut
			var card []func(i18n.Lang) string
			for _, f := range []struct {
				want, now *bool
				put       assistantwire.AgentsDisplayPut
				text      string
			}{
				{in.ShowBotmux, now.ShowBotmux, assistantwire.AgentsDisplayPut{ShowBotmux: in.ShowBotmux}, "assistant-settings_owned.display_show_botmux"},
				{in.UseHerdrTabName, now.UseHerdrTabName, assistantwire.AgentsDisplayPut{UseHerdrTabName: in.UseHerdrTabName}, "assistant-settings_owned.display_herdr_tab_name"},
			} {
				if f.want == nil || *f.want == *f.now {
					continue
				}
				puts = append(puts, f.put)
				on, key := *f.want, f.text
				card = append(card, func(l i18n.Lang) string {
					return i18n.T(l, key, i18n.Args{"before": onOff(l, !on), "after": onOff(l, on)})
				})
			}
			if len(puts) == 0 {
				return &Change{Summary: "agents.display is unchanged"}, nil
			}
			return &Change{Card: lines(card), Apply: func(ctx context.Context) (string, error) {
				for _, p := range puts {
					if _, err := o.Display.Put(ctx, p); err != nil {
						return "", err
					}
				}
				return "agents.display saved; the apps show it from their next read of the Agents list.", nil
			}}, nil
		})
}

// ---- knowledge.store ----

const knowledgeSchema = `{"type":"object","additionalProperties":false,"required":["mode","revision"],"properties":{` +
	`"mode":{"enum":["local","remote"]},"checkout":{"type":"string","description":"an absolute path; empty for a local store: the manager's own"},` +
	`"branch":{"type":"string","description":"empty: knowledge"},"remote_name":{"type":"string","description":"remote only; empty: origin"},` +
	`"remote_url":{"type":"string","description":"remote only: a Git URL without user or password"},` +
	`"revision":{"type":"string","description":"the revision get shows; empty while no store is mounted"}}}`

// knowledge is knowledge.store: its redacted status, and mounting or changing it as Settings › Knowledge does.
func (o Owned) knowledge() Entry {
	e := ownedEntry("knowledge.store", "assistant-knowledge.title",
		"the Git knowledge store on the manager's computer: get reads its redacted status (mode, branch, sync, counts and its "+
			"revision); set mounts or changes it, a local checkout (created when the directory is empty) or a clone of a Git "+
			"remote. Credentials are never part of the value: a remote is reached with the computer's own Git setup",
		`{"mode": "local" or "remote", "checkout"?: an absolute path, "branch"?, "remote_name"?, "remote_url"? (remote only), `+
			`"revision": from get}`, []string{"get", "set"},
		Meta{Applies: "once saved: knowledge reads and writes use the new store; a remote store whose checkout is empty is cloned first",
			Preflight: "its fields and nothing else; mode local or remote; an absolute checkout; a branch and a remote name that are " +
				"not options; a remote URL without user or password; and the revision get shows, so a store changed meanwhile is refused",
			Schema: json.RawMessage(knowledgeSchema)},
		o.Knowledge.StatusText,
		func(ctx context.Context, _ string, raw json.RawMessage) (*Change, error) {
			cfg, err := o.Knowledge.DecodeConfig(raw)
			if err != nil {
				return nil, fmt.Errorf("knowledge.store takes %s; nothing was changed (%v)", knowledgeValue, err)
			}
			return &Change{Card: func(l i18n.Lang) string { return i18n.T(l, "assistant-settings_owned.knowledge_"+cfg.Mode) },
				Apply: func(ctx context.Context) (string, error) {
					if err := o.Knowledge.Configure(ctx, cfg); err != nil {
						return "", fmt.Errorf("knowledge.store was not changed: %w", err)
					}
					return "knowledge.store is now a " + cfg.Mode + " store; get shows its status.", nil
				}}, nil
		})
	e.NoCurrent = true // its status reads the checkout
	return e
}

const knowledgeValue = `{"mode": "local" or "remote", "checkout"?, "branch"?, "remote_name"?, "remote_url"?, "revision": from get}`
