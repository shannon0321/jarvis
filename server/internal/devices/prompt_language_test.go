package devices

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/devices/inputdelivery"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestDeliveryParamsPreserveUnownedFields(t *testing.T) {
	t.Parallel()
	d := &Devices{}
	d.opts.ManagerID = "helper"
	d.opts.PromptLanguage = func() string { return "English" }
	proof := proto.SourcePermission{At: time.Unix(1, 0).UTC(), Session: "sender", Generation: "one", Class: "prompting", Digest: strings.Repeat("a", 64)}
	raw := json.RawMessage(`{"TeXt":"<persona-context kind=\"skill\" ref=\"opaque\">review</persona-context>\nReview",
		"SKILL_OWNER":"","OWNER_INPUT":{},"owner\u005finput":null,"prompt_language":false,"PROMPT_LANGUAGE":[],
		"\u017fource_permission":true,"Source_Permission":null,"FROM_MODE":{"class":"bypass"},
		"future":{"id":9007199254740993},"future":{"owner_input":true,"prompt_language":"nested"},
		"owner-input":"unchanged","parts":[null,false,{"from_mode":true}]}`)
	params, err := d.prepareSessionSkills(raw)
	if err != nil {
		t.Fatal(err)
	}
	params, err = inputdelivery.RewriteOwnerInput(params, true)
	if err != nil {
		t.Fatal(err)
	}
	params, err = d.promptLanguageParams("session.send", params)
	if err != nil {
		t.Fatal(err)
	}
	params, source, err := sourcePermissionParams(devicewire.WithSourcePermission(t.Context(), proof), params, true)
	if err != nil || !source {
		t.Fatalf("source = %t, err = %v", source, err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(params, &fields); err != nil || fields["TeXt"] == nil || fields["SKILL_OWNER"] != nil ||
		fields["OWNER_INPUT"] != nil || fields["PROMPT_LANGUAGE"] != nil || fields["Source_Permission"] != nil {
		t.Fatalf("unexpected field names in %s (%v)", params, err)
	}
	var got struct {
		Skill    string                 `json:"skill_owner"`
		Owner    bool                   `json:"owner_input"`
		Language string                 `json:"prompt_language"`
		Source   proto.SourcePermission `json:"source_permission"`
		FromMode json.RawMessage        `json:"from_mode"`
		Other    string                 `json:"owner-input"`
		Parts    json.RawMessage
		Future   struct {
			ID       int64
			Owner    bool   `json:"owner_input"`
			Language string `json:"prompt_language"`
		}
	}
	if err := json.Unmarshal(params, &got); err != nil || got.Skill != "agents:helper" || !got.Owner || got.Language != "English" ||
		got.Source != proof || got.FromMode != nil || got.Other != "unchanged" || string(got.Parts) != `[null,false,{"from_mode":true}]` ||
		got.Future.ID != 9007199254740993 || !got.Future.Owner || got.Future.Language != "nested" {
		t.Fatalf("projected input = %s (%v)", params, err)
	}
}

func TestDeliveryParamsWithoutManagerFieldsPassThrough(t *testing.T) {
	t.Parallel()
	d := &Devices{}
	raw := json.RawMessage(`{ "text": "sample", "future": [1, 2], "owner-input": true }`)
	params, err := d.prepareSessionSkills(raw)
	if err != nil {
		t.Fatal(err)
	}
	params, err = inputdelivery.RewriteOwnerInput(params, false)
	if err != nil {
		t.Fatal(err)
	}
	params, err = d.promptLanguageParams("session.send", params)
	if err != nil {
		t.Fatal(err)
	}
	params, source, err := sourcePermissionParams(t.Context(), params, false)
	if err != nil || source || string(params) != string(raw) {
		t.Fatalf("unchanged request = %s (%v)", params, err)
	}
}

func TestAgentPromptLanguageAtNodeBoundary(t *testing.T) {
	d := newTestDevices(t)
	n := &testNode{info: &proto.NodeInfo{Version: "test", Protocol: nodeproto.Version, Capabilities: nodeproto.Announced}}
	connectedMachine(t, d, "box", n)
	locale := "English"
	d.opts.PromptLanguage = func() string { return locale }
	raw := json.RawMessage(`{"session_id":"s","text":"Original 原文","PROMPT_LANGUAGE":"forged","prompt_Language":"forged","owner_input":true}`)
	for _, language := range []string{"English", "简体中文", ""} {
		locale = language
		for _, method := range []string{"session.send", "codex.answer"} {
			for _, direct := range []bool{false, true} {
				var err error
				if direct {
					_, err = d.CallNode(context.Background(), "box", method, raw)
				} else {
					_, err = d.Call(context.Background(), devicewire.NodeCall{MachineID: "box", Method: method, Params: raw})
				}
				if err != nil {
					t.Fatal(err)
				}
				calls := n.seen(method + " ")
				last := calls[len(calls)-1]
				var fields map[string]any
				if err := json.Unmarshal([]byte(strings.TrimPrefix(last, method+" ")), &fields); err != nil {
					t.Fatal(err)
				}
				if fields["text"] != "Original 原文" || fields["owner_input"] != nil {
					t.Fatalf("locale altered source or authority: %s", last)
				}
				count := 0
				for key := range fields {
					if strings.EqualFold(key, "prompt_language") {
						count++
					}
				}
				if language == "" {
					if count != 0 {
						t.Fatal(last)
					}
				} else if count != 1 || fields["prompt_language"] != language {
					t.Fatal(last)
				}
			}
		}
	}
	// A nil callback behaves like an old manager: caller fields cannot choose locale.
	d.opts.PromptLanguage = nil
	out, err := d.promptLanguageParams("session.send", raw)
	if err != nil || strings.Contains(strings.ToLower(string(out)), "prompt_language") {
		t.Fatalf("legacy callback: %s %v", out, err)
	}
	for _, invalid := range []string{`[]`, `"not an object"`, `{`} {
		if _, err := d.promptLanguageParams("session.send", json.RawMessage(invalid)); err == nil {
			t.Fatal("malformed object accepted")
		}
	}
}
