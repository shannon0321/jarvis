package inbox

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/connector"
)

// listedDrops are what listed() leaves out of an item with every exported field set (TestListedKeys), as JSON key
// paths ("chain[].turn_at"; a map's one key is "x"), each with why. A path covers the paths under it.
// Check the list boundary against the encoded record and the Hub wire fixtures.
var listedDrops = map[string]string{
	// The item's bookkeeping, persisted, not listed (inbox.go: InboxItem).
	"context":    "the conversation as text, for triage and Hand to AI; GET /api/v1/inbox/{id} returns it",
	"last":       "bookkeeping: the newest message position or mail uid",
	"triaged_at": "bookkeeping: Last when it was triaged",
	"body_of":    "bookkeeping: Last when a mail's full text was read",
	"folder_of":  "bookkeeping: Last when the model was asked for its folder",
	"rules":      "the item's own triage rules, from its connector",
	"triage_rev": "bookkeeping: the tier criteria's revision it was sorted under",
	"rule_of":    "bookkeeping: Last when the rules gave the tier",
	"settled_of": "bookkeeping: the evidence it was filed on as handled elsewhere",
	"sent_of":    "bookkeeping: Last when Persona sent a reply",
	"replied_of": "bookkeeping: Last when a state report recorded the owner's reply",
	"arrived_of": "bookkeeping: what ArrivedAt stamps",
	"arrived_at": "bookkeeping: when it first held Last",
	"meta":       "the connector's event meta, kept and handed back as it is",
	"group":      "the event's conversation (inbox_group.go)",
	"chain_seq":  "bookkeeping: numbers the chain's entries",
	"title_by":   "who wrote the title (inbox_follow.go): kept, not listed",
	// Kept so that Undo of a merge puts the title back (inbox_merge_title.go).
	"pre_merge_title":    "kept for Undo of a merge",
	"pre_merge_title_by": "kept for Undo of a merge",
	"merge_title":        "kept for Undo of a merge",
	// Deterministic PR/Issue to-do auto-forward bookkeeping (inbox_forward.go: InboxTodoForward).
	"todo_forward.last": "bookkeeping: the item's Last when deterministic auto-forward last acted",
	"chain[].turn_at":   "node-side dedup bookkeeping (listedChain)",
	"connector.avatar":  "the source's own value: the apps load avatar_url instead",
	// The list shows a kept translation's subject and preview; the body is fetched when the mail opens.
	"translations.x.text":              "the whole body",
	"translations.x.of":                "the item's Last it translates",
	"translations.x.model_fingerprint": "which model translated it",
}

// listedDropsOpenPRs are paths open PRs add to the item and leave out of the list: listed here so those PRs merge
// without touching this file. Move an entry to listedDrops when its PR lands; drop it when the PR closes.
var listedDropsOpenPRs = map[string]string{
	"tier_was":       "#4512: what the item had before the user moved it, for Undo",
	"reply_approval": "#9790, #10580, #10587: the overdue reply reminder's receipt",
}

// listed() lists every key of a filled item but listedDrops, adds none, and computes the keys it owns (status, now,
// version, mutes, conversation, the connector's avatar_url). Two items: one open (in a section) and one done.
func TestListedKeys(t *testing.T) {
	open := filledInboxItem(t)
	open.DoneAt, open.MergedInto = nil, "" // open(): in a section, so listed() writes status
	done := filledInboxItem(t)
	done.DoneBy = "user" // a known filing, so listed() writes its now key
	for _, c := range []struct {
		name  string
		it    *InboxItem
		drops []string // past listedDrops
	}{
		{"open", open, nil},
		{"done", done, []string{"status"}}, // a done item has no section
	} {
		t.Run(c.name, func(t *testing.T) {
			all, listed := jsonPaths(t, c.it), jsonPaths(t, c.it.listed())
			dropped := func(p string) (string, bool) {
				for {
					if why, ok := listedDrops[p]; ok {
						return why, true
					}
					if why, ok := listedDropsOpenPRs[p]; ok {
						return why, true
					}
					if slices.Contains(c.drops, p) {
						return "this case's", true
					}
					i := strings.LastIndexAny(p, ".[")
					if i < 0 {
						return "", false
					}
					p = p[:i]
				}
			}
			for _, p := range all {
				why, drop := dropped(p)
				switch in := slices.Contains(listed, p); {
				case drop && in:
					t.Errorf("listed() lists %s, which listedDrops leaves out (%s)", p, why)
				case !drop && !in:
					t.Errorf("listed() leaves out %s: list it, or add it to listedDrops with why the list does not carry it", p)
				}
			}
			for _, p := range listed {
				if !slices.Contains(all, p) {
					t.Errorf("listed() adds %s, which the item does not have", p)
				}
			}
		})
	}
	// Every entry still names something: an item without the path no longer has it to leave out.
	all := jsonPaths(t, filledInboxItem(t))
	for p := range listedDrops {
		if !slices.Contains(all, p) {
			t.Errorf("listedDrops names %s, which InboxItem no longer has: drop the entry", p)
		}
	}
	for _, key := range []string{"status", "now", "version", "mutes", "conversation", "connector.avatar_url"} {
		if !slices.Contains(jsonPaths(t, open.listed()), key) {
			t.Errorf("listed() does not write %s for the open item", key)
		}
	}
}

// filledInboxItem is an item with every exported field set, at every depth (TestListedKeys), plus the few values
// listed() reads to decide what it writes.
func filledInboxItem(t *testing.T) *InboxItem {
	t.Helper()
	it := &InboxItem{}
	fillExported(t, reflect.ValueOf(it).Elem(), "InboxItem", nil)
	it.Connector.Tags[0].Key = connector.TagRepo // mutesOf offers only a repository, chat or sender
	return it
}

// fillExported sets v and every exported field under it to a value that encodes: strings "x", numbers 1, true, a
// fixed time, one element in each list and map (key "x"). A struct type met again under itself stays zero.
func fillExported(t *testing.T, v reflect.Value, path string, outer []reflect.Type) {
	t.Helper()
	if v.Type() == reflect.TypeFor[time.Time]() {
		v.Set(reflect.ValueOf(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)))
		return
	}
	if v.Type() == reflect.TypeFor[json.RawMessage]() {
		v.SetBytes([]byte(`"x"`))
		return
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString("x")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(1)
	case reflect.Float32, reflect.Float64:
		v.SetFloat(1)
	case reflect.Pointer:
		if slices.Contains(outer, v.Type().Elem()) {
			return
		}
		v.Set(reflect.New(v.Type().Elem()))
		fillExported(t, v.Elem(), path, outer)
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fillExported(t, v.Index(0), path+"[]", outer)
	case reflect.Map:
		if v.Type().Key().Kind() != reflect.String {
			t.Fatalf("%s: a map keyed by %s: teach fillExported its key", path, v.Type().Key())
		}
		e := reflect.New(v.Type().Elem()).Elem()
		fillExported(t, e, path+".x", outer)
		v.Set(reflect.MakeMap(v.Type()))
		v.SetMapIndex(reflect.ValueOf("x").Convert(v.Type().Key()), e)
	case reflect.Struct:
		outer = append(outer, v.Type())
		for i := range v.NumField() {
			if f := v.Type().Field(i); f.IsExported() {
				fillExported(t, v.Field(i), path+"."+f.Name, outer)
			}
		}
	case reflect.Interface:
		if !reflect.TypeFor[string]().Implements(v.Type()) {
			t.Fatalf("%s: an interface a string does not satisfy: teach fillExported a value for it", path)
		}
		v.Set(reflect.ValueOf("x"))
	default:
		t.Fatalf("%s: a field of kind %s: teach fillExported a value for it", path, v.Kind())
	}
}

// jsonPaths are the key paths v encodes to: "agent.draft", "chain[].kind", "translations.x.subject", sorted.
func jsonPaths(t *testing.T, v any) []string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var doc any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	paths := map[string]bool{}
	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		switch v := v.(type) {
		case map[string]any:
			for k, e := range v {
				p := k
				if prefix != "" {
					p = prefix + "." + k
				}
				paths[p] = true
				walk(p, e)
			}
		case []any:
			for _, e := range v {
				walk(prefix+"[]", e)
			}
		}
	}
	walk("", doc)
	return slices.Sorted(maps.Keys(paths))
}
