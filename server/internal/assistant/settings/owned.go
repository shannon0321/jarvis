package settings

import (
	"bytes"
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
	Resources Resources
	Display   AgentsDisplay
	Knowledge KnowledgeStore
}

// Entries are the keys of the owners given.
func (o Owned) Entries() []Entry {
	var out []Entry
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

func orNothing(s []string) string {
	if len(s) == 0 {
		return "nothing"
	}
	return strings.Join(s, ", ")
}

// ---- agents.display ----

const displaySchema = `{"type":"object","additionalProperties":false,"required":["use_herdr_tab_name"],` +
	`"properties":{"use_herdr_tab_name":{"type":"boolean"}}}`

func (o Owned) display() Entry {
	read := func(ctx context.Context) (json.RawMessage, error) {
		d, err := o.Display.Read(ctx)
		if err != nil {
			return nil, err
		}
		return json.Marshal(d)
	}
	get := func(ctx context.Context) (string, error) {
		raw, err := read(ctx)
		return string(raw), err
	}
	meta := Meta{Applies: "at once, for every app of this manager on its next read of the Agents list",
		Preflight: "use_herdr_tab_name must be true or false",
		Schema:    json.RawMessage(displaySchema), Raw: read}
	return ownedEntry("agents.display", "assistant-settings_owned.title_agents_display",
		"use_herdr_tab_name names a session in a herdr tab after the tab. It is off by default and affects display only.",
		`{"use_herdr_tab_name": true or false}`,
		[]string{"get", "set"}, meta, get,
		func(ctx context.Context, _ string, raw json.RawMessage) (*Change, error) {
			var in assistantwire.AgentsDisplayPut
			if err := strictJSON(raw, &in); err != nil || in.UseHerdrTabName == nil {
				return nil, errors.New(`value must be {"use_herdr_tab_name": true or false}`)
			}
			now, err := o.Display.Read(ctx)
			if err != nil {
				return nil, err
			}
			on := *in.UseHerdrTabName
			if on == now.UseHerdrTabName {
				return &Change{Summary: "agents.display is unchanged"}, nil
			}
			return &Change{Card: func(l i18n.Lang) string {
				return i18n.T(l, "assistant-settings_owned.display_herdr_tab_name", i18n.Args{"before": onOff(l, now.UseHerdrTabName), "after": onOff(l, on)})
			}, Apply: func(ctx context.Context) (string, error) {
				if _, err := o.Display.Put(ctx, in); err != nil {
					return "", err
				}
				return "agents.display saved. The apps show it from their next read of the Agents list.", nil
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
