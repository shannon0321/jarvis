package main

import (
	"encoding/json"
	"encoding/json/jsontext"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func checkCoreValue(t *testing.T, defs wireDefinitions, name string, value any) wireObject {
	t.Helper()
	data := encodeWire(t, value)
	defs.observeRoot(t, name, data, nil)
	return decodeWire[wireObject](t, data)
}

func checkMember(t *testing.T, object wireObject, key, want string) {
	t.Helper()
	if got := string(object[key]); got != want {
		t.Errorf("%s: got %q, want %q (empty means omitted)", key, got, want)
	}
}

func TestCoreRawMessagesPreserveJSONValues(t *testing.T) {
	t.Parallel()
	defs := readCoreContract(t)
	for _, tc := range []struct{ name, raw string }{
		{"omitted", ""},
		{"null", `null`},
		{"boolean", `false`},
		{"number", `0`},
		{"string", `"example"`},
		{"array", `[1,null]`},
		{"object", `{"nested":[true]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := json.RawMessage(tc.raw)
			item := checkCoreValue(t, defs, "ItemWire", proto.Item{ToolInput: input})
			checkMember(t, item, "tool_input", tc.raw)
			interaction := checkCoreValue(t, defs, "InteractionWire", proto.Interaction{
				ToolInput: input, Elicitation: &proto.Elicitation{RequestedSchema: input},
			})
			checkMember(t, interaction, "tool_input", tc.raw)
			elicitation := decodeWire[wireObject](t, interaction["elicitation"])
			checkMember(t, elicitation, "requested_schema", tc.raw)
		})
	}
}

func TestCoreSessionPreservesPackedAndFlattenedFields(t *testing.T) {
	t.Parallel()
	defs := readCoreContract(t)
	var session proto.Session
	if err := json.Unmarshal([]byte(`{"session_id":"example","started_by_jarvis":true}`), &session); err != nil {
		t.Fatal(err)
	}
	if !session.StartedByPersona {
		t.Fatal("legacy launch flag did not populate the Session")
	}
	session.TitleSource = proto.TitleSourceRuntime
	session.Capabilities = &proto.SessionCapabilities{
		PermissionModes: proto.PermissionModeSetOf("bypassPermissions", "default"),
	}
	session.SetParentAgentID("parent")
	session.SetStartedAt(time.Unix(1, 0).UTC())
	for _, value := range []any{session, &session} {
		row := checkCoreValue(t, defs, "SessionWire", value)
		checkMember(t, row, "started_by_persona", `true`)
		checkMember(t, row, "started_by_jarvis", `true`)
		checkMember(t, row, "title_source", `"runtime"`)
		checkMember(t, row, "parent_agent_id", `"parent"`)
		checkMember(t, row, "started_at", `"1970-01-01T00:00:01Z"`)
		checkMember(t, row, "hierarchy", "")
		capabilities := decodeWire[wireObject](t, row["capabilities"])
		checkMember(t, capabilities, "permission_modes", `["default","bypassPermissions"]`)
	}

	sparse := proto.Session{Capabilities: &proto.SessionCapabilities{}}
	sparse.SetParentAgentID("parent")
	row := checkCoreValue(t, defs, "SessionWire", &sparse)
	checkMember(t, row, "started_by_persona", `false`)
	checkMember(t, row, "started_by_jarvis", `false`)
	checkMember(t, row, "started_at", "")
	checkMember(t, row, "title_source", "")
	capabilities := decodeWire[wireObject](t, row["capabilities"])
	checkMember(t, capabilities, "permission_modes", "")
}

func TestCoreInteractionDistinguishesZeroNullEmptyAndOmitted(t *testing.T) {
	t.Parallel()
	defs := readCoreContract(t)
	var count int
	var reversible bool
	interaction := proto.Interaction{
		Reversible: &reversible, ReviewCount: &count,
		Questions: []proto.Question{{Options: nil}, {Options: []proto.QuestionOption{}}},
	}
	row := checkCoreValue(t, defs, "InteractionWire", interaction)
	checkMember(t, row, "reversible", `false`)
	checkMember(t, row, "review_count", `0`)
	questions := decodeWire[[]wireObject](t, row["questions"])
	if len(questions) != 2 {
		t.Fatalf("want two encoded questions, got %d", len(questions))
	}
	checkMember(t, questions[0], "options", `null`)
	checkMember(t, questions[1], "options", `[]`)

	omitted := checkCoreValue(t, defs, "InteractionWire", proto.Interaction{})
	checkMember(t, omitted, "reversible", "")
	checkMember(t, omitted, "review_count", "")
	checkMember(t, omitted, "questions", "")
}

func TestCoreContractCoversHubWireRows(t *testing.T) {
	t.Parallel()
	defs := readCoreContract(t)
	type fixture struct {
		Name  string                    `json:"name"`
		Input map[string]jsontext.Value `json:"input"`
	}
	for _, tc := range []struct{ file, root, field string }{
		{"items", "ItemWire", "items"},
		{"item_events", "ItemWire", "items"},
		{"interactions", "InteractionWire", "interaction"},
		{"interactions", "InteractionWire", "interactions"},
		{"sessions", "SessionWire", "sessions"},
	} {
		t.Run(tc.file+"/"+tc.field, func(t *testing.T) {
			rows := 0
			for _, example := range readWireFile[[]fixture](t, "../../../../spec/fixtures/wire/"+tc.file+".json") {
				// The sessions event carries proto.Session. The HTTP list also has summary projections.
				if tc.file == "sessions" && string(example.Input["type"]) != `"sessions"` {
					continue
				}
				value := example.Input[tc.field]
				switch value.Kind() {
				case '{':
					defs.observe(t, wireShape{Ref: "#/$defs/" + tc.root}, value, example.Name, nil)
					rows++
				case '[':
					for _, row := range decodeWire[[]jsontext.Value](t, value) {
						defs.observe(t, wireShape{Ref: "#/$defs/" + tc.root}, row, example.Name, nil)
						rows++
					}
				}
			}
			if rows == 0 {
				t.Fatal("no matching Hub wire rows")
			}
			t.Logf("checked %d Hub wire rows", rows)
		})
	}
}

func TestSessionPresenceFollowsEncoding(t *testing.T) {
	t.Parallel()
	defs := readCoreContract(t)
	var tags []string
	var pending []proto.UndeliveredMessage
	row := checkCoreValue(t, defs, "SessionWire", proto.Session{Tags: &tags, Undelivered: &pending})
	for _, name := range []string{"tags", "undelivered"} {
		checkMember(t, row, name, "null")
		if slices.Contains(defs["SessionWire"].Required, name) {
			t.Errorf("%s must be optional", name)
		}
	}
	for _, name := range []string{"started_by_jarvis", "state_since", "seen_at"} {
		if !slices.Contains(defs["SessionWire"].Required, name) {
			t.Errorf("%s must be present even on a zero session", name)
		}
	}
}
