package settings

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// describe is one key in full: its value and schema, its risk, when a change applies, what is checked first, how it is
// undone and the value in effect. launchers and the connections key are their owners' (they take action describe).
func (d *Domain[P]) describe(ctx context.Context, key string, entries []Entry) (string, error) {
	if key == "" {
		return "", errors.New("describe takes a key (list shows the domains, list with a prefix their keys)")
	}
	var matches []string
	for _, e := range entries {
		if strings.HasPrefix(e.Key, key+".") {
			matches = append(matches, e.Key)
		}
		if e.Key != key {
			continue
		}
		in := prompts.SettingsDescribe{Key: e.Key, Title: e.Setting.Title, About: e.About, Actions: strings.Join(e.Actions, ", "),
			Value: e.Value, Risk: riskOf(e.Meta.Risk), Applies: e.Meta.Applies, Preflight: e.Meta.Preflight, Revert: e.Meta.Raw != nil,
			DryRun: cmp.Or(e.DryRun, assistantwire.DryRunSupported)}
		if e.Title != nil {
			in.Title = e.Title(i18n.En)
		}
		if len(e.Meta.Schema) > 0 {
			in.Schema = string(e.Meta.Schema)
		}
		if !e.NoCurrent && e.DescribeCurrent != nil {
			if v, err := e.DescribeCurrent(ctx); err == nil {
				in.Current = v
			}
		} else if !e.NoCurrent && e.Get != nil {
			if v, err := e.Get(ctx); err == nil {
				in.Current = textfmt.Clip(textfmt.OneLine(v), 400)
			}
		}
		return prompts.RenderSettingsDescribe(in), nil
	}
	hub, err := d.deps.Hub.List(ctx)
	if err != nil {
		return "", err
	}
	for _, st := range hub {
		if strings.HasPrefix(st.Key, key+".") {
			matches = append(matches, st.Key)
		}
		if st.Key == key {
			in := prompts.SettingsDescribe{Key: st.Key, Title: st.Title, About: st.About, Actions: strings.Join(st.Actions, ", "),
				Value: st.Value, Risk: st.Risk, Applies: st.Applies, Schema: string(st.Schema), Current: st.Current, Relayed: true,
				DryRun: cmp.Or(st.DryRun, assistantwire.DryRunUnsupported)}
			if st.Risk == "" { // an owner that does not say: hub and extension settings apply at once unless they take a secret
				in.Risk, in.Applies = RiskNormal, cmp.Or(st.Applies, "at once, by the hub or the extension that owns it; a secret it takes is typed on the owner's card")
			}
			return prompts.RenderSettingsDescribe(in), nil
		}
	}
	if len(matches) > 0 {
		return "", fmt.Errorf("no setting %q. Did you mean %s?", key, strings.Join(matches, ", "))
	}
	return "", fmt.Errorf("no setting %q (list shows the domains, list with a prefix their keys)", key)
}

func riskOf(r string) string {
	if r == "" {
		return RiskNormal
	}
	return r
}
