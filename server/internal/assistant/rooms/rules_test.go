package rooms

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

const us, them = "side_aaaaaaaaaaaaaaaaaaaaaaaa", "side_bbbbbbbbbbbbbbbbbbbbbbbb"

// talk builds lines from words: "a" our person, "A" our assistant, "b" theirs, "B" their assistant, "s" a stopped
// event and "t" a card of theirs; the number of each is its place.
func talk(who string) (out []roomstore.Line) {
	for i, w := range who {
		side, assistant, kind, body := us, false, assistantwire.RoomKindSaid, `{"text":"hi"}`
		switch w {
		case 'A':
			assistant = true
		case 'b':
			side = them
		case 'B':
			side, assistant = them, true
		case 's':
			kind, body = assistantwire.RoomKindEvent, `{"what":"stopped"}`
		case 't':
			side, assistant, kind, body = them, true, assistantwire.RoomKindTask, `{"card":"c","title":"Check","state":"done"}`
		}
		out = append(out, roomstore.Line{ID: string(w) + "_" + string(rune('0'+i)), Seq: int64(i + 1), Side: side, Assistant: assistant,
			Kind: kind, Body: json.RawMessage(body)})
	}
	return out
}

func TestWhoWakesTheAssistant(t *testing.T) {
	for _, c := range []struct {
		talk  string
		heard int64
		want  bool
	}{
		{"a", 0, true}, // the owner's own words
		{"b", 0, true}, // the colleague's
		{"B", 0, true}, // the other assistant's
		{"A", 0, false},
		{"bAt", 1, false}, // our own lines and cards after what was read
		{"s", 0, false},
		{"b", 1, false},
		{"bAAAAAA" + "B", 7, false}, // six of ours since a person: the other assistant no longer wakes it
		{"bAAAAA" + "B", 6, true},   // five do
		{"AAAAAA" + "b" + "B", 7, true},
		{"bAAAAAA" + "a", 7, true}, // a person always does
		{"bAAAAAA" + "B" + "b", 7, true},
	} {
		if got := wakes(talk(c.talk), nil, assistantwire.RoomPerson{Side: us}, false, c.heard); got != c.want {
			t.Errorf("wakes(%q after %d) = %v", c.talk, c.heard, got)
		}
	}
}

func TestWhenTheAssistantsStop(t *testing.T) {
	for _, c := range []struct {
		talk string
		want bool
	}{
		{"bAAAAA", false},
		{"bAAAAAA", true},
		{"bABABABABABA", true},
		{"bAAAAAAs", false}, // said once
		{"bAAAAAAsBA", false},
		{"bsaAAAAAA", true}, // a person's line starts anew
		{"AAAAAAb", false},
	} {
		if got := stops(talk(c.talk), us, stopAfter); got != c.want {
			t.Errorf("stops(%q) = %v", c.talk, got)
		}
	}
	if id := lastPersonLine(talk("abAB")); id != "b_1" {
		t.Errorf("last person: %q", id)
	}
	if eventID("room_1", "stopped:x") == eventID("room_1", "stopped:y") || eventID("room_1", "k") != eventID("room_1", "k") {
		t.Error("an event's id is one per room and key")
	}
}

func words3000(n int) json.RawMessage {
	raw, _ := json.Marshal(assistantwire.RoomSaidBody{Text: strings.Repeat("é", n)})
	return raw
}

func TestWhatATurnTells(t *testing.T) {
	long := func(n int, who string) roomstore.Line {
		l := talk(who)[0]
		l.Body = words3000(n)
		return l
	}
	ids := func(lines []roomstore.Line) (out []string) {
		for _, l := range lines {
			out = append(out, l.ID)
		}
		return out
	}
	// Not our own lines, not events.
	told, earlier := forTurn(talk("abABst"), us)
	if got := ids(told); earlier || !slices.Equal(got, []string{"a_0", "b_1", "B_3", "t_5"}) {
		t.Errorf("told %v %v", got, earlier)
	}
	// The newest 3,000 characters.
	told, earlier = forTurn([]roomstore.Line{long(2000, "a"), long(1001, "b")}, us)
	if len(told) != 1 || !earlier || told[0].Side != them {
		t.Errorf("trimmed: %v %v", ids(told), earlier)
	}
	told, earlier = forTurn([]roomstore.Line{long(2000, "a"), long(1000, "b")}, us)
	if len(told) != 2 || earlier {
		t.Errorf("all fit: %v %v", ids(told), earlier)
	}
	// A newest line that is longer alone is cut, not dropped.
	told, earlier = forTurn([]roomstore.Line{long(10, "a"), long(5000, "b")}, us)
	if len(told) != 1 || !earlier || saidBody(told[0]).Text != strings.Repeat("é", toldRunes)+"…" {
		t.Errorf("cut: %v %v %d", ids(told), earlier, len(saidBody(told[0]).Text))
	}

	for who, want := range map[string]string{"a": "a_0", "aa": "a_1", "ab": "", "aA": "", "at": "", "b": "", "": ""} {
		got := ""
		if o := ownersTurn(talk(who), us); o != nil {
			got = o.ID
		}
		if got != want {
			t.Errorf("owner's turn of %q: %q, want %q", who, got, want)
		}
	}
}

func TestWhereARoomStands(t *testing.T) {
	now := time.Now()
	side := func(agreed bool) roomstore.Person {
		if agreed {
			return roomstore.Person{Agreed: &now}
		}
		return roomstore.Person{}
	}
	for want, r := range map[string]roomstore.Room{
		"invited":   {People: []roomstore.Person{side(true)}},
		"comparing": {People: []roomstore.Person{side(true), side(false)}},
		"open":      {People: []roomstore.Person{side(true), side(true)}},
		"closed":    {People: []roomstore.Person{side(true), side(true)}, Closed: &now},
	} {
		if got := state(r); got != want {
			t.Errorf("state %q, want %q", got, want)
		}
	}
}

// What crosses is built from public fields, its texts past the guard, within the limits of a call.
func TestWhatMayCross(t *testing.T) {
	guard := func(s string) string {
		if strings.Contains(s, "secret") {
			return "credential"
		}
		return ""
	}
	body := func(v any) json.RawMessage {
		raw, _ := json.Marshal(v)
		return raw
	}
	lines := []roomstore.Line{
		{ID: "line_1", Seq: 1, Side: us, Kind: "said", Body: json.RawMessage(`{"text":"hi","note":"local"}`), Todo: "todo_x", Held: "private"},
		{ID: "line_2", Seq: 2, Side: us, Kind: "task", Body: body(assistantwire.RoomTaskBody{Card: "card_1", Title: "a secret title", State: "done"}), Todo: "todo_x"},
		{ID: "line_3", Seq: 3, Side: us, Kind: "said", Body: body(assistantwire.RoomSaidBody{Text: "my secret"})},
		{ID: "line_4", Seq: 4, Side: them, Kind: "said", Body: body(assistantwire.RoomSaidBody{Text: "their secret is theirs"})},
		{ID: "line_5", Seq: 5, Side: us, Kind: "event", Body: json.RawMessage(`{"what":"stopped"}`)},
	}
	out := compose(half{mine: us, frames: []frame{{room: "room_1", have: 3, now: "dancing", lines: lines}}, agreed: true,
		me: &assistantwire.RoomProfile{Name: "my secret name", Assistant: "Friday", Hue: "teal", Look: "../etc", Photo: "data:text/plain,x",
			Team: "my secret team"}}, guard)
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"local", "todo_x", "private", "secret title", "my secret", "secret team", "dancing", "etc", "data:text"} {
		if bytes.Contains(raw, []byte(word)) {
			t.Errorf("%q crossed: %s", word, raw)
		}
	}
	var ids []string
	for _, l := range out.Rooms[0].Lines {
		ids = append(ids, l.ID)
	}
	if !slices.Equal(ids, []string{"line_1", "line_4", "line_5"}) || !out.Agreed || out.V != 1 || out.Me.Assistant != "Friday" || out.Rooms[0].Have != 3 {
		t.Errorf("crossed: %v %+v", ids, out.Me)
	}

	var many []roomstore.Line
	for i := range 150 {
		many = append(many, roomstore.Line{ID: "line_x", Seq: int64(i), Side: us, Kind: "said", Body: body(assistantwire.RoomSaidBody{Text: "x"})})
	}
	call := func(lines ...roomstore.Line) half {
		return half{mine: us, frames: []frame{{room: "room_1", lines: lines}}}
	}
	if got := len(compose(call(many...), guard).Rooms[0].Lines); got != assistantwire.RoomCallLines {
		t.Errorf("lines in a call: %d", got)
	}
	big := roomstore.Line{ID: "line_b", Side: us, Kind: "poll", Body: body(map[string]string{"x": strings.Repeat("y", 100<<10)})}
	if got := len(compose(call(big, big, big), guard).Rooms[0].Lines); got != 2 {
		t.Errorf("bytes in a call: %d lines", got)
	}
	huge := roomstore.Line{ID: "line_h", Side: us, Kind: "poll", Body: body(map[string]string{"x": strings.Repeat("y", 300<<10)})}
	if got := len(compose(call(huge), guard).Rooms[0].Lines); got != 1 {
		t.Errorf("one line always goes: %d", got)
	}
	if empty := compose(half{mine: us, key: "k"}, guard); empty.Rooms != nil || empty.Key != "k" {
		t.Errorf("without a room: %+v", empty)
	}
}

func photo(t *testing.T, side int) string {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, side, side)), nil); err != nil {
		t.Fatal(err)
	}
	return photoURLHead + base64.StdEncoding.EncodeToString(buf.Bytes())
}

// What a colleague's side sends is bounded before anything keeps it.
func TestTheMergeOfAHalf(t *testing.T) {
	small := photo(t, 16)
	got := theirProfile(assistantwire.RoomProfile{Name: " Al\u202eice\n\tB ", Assistant: strings.Repeat("k", 60), Hue: "teal",
		Look: "persona-robot", Photo: small, Team: "Bill\u202eing\n" + strings.Repeat("s", 60)})
	if got.Name != "Alice  B" || len(got.Assistant) != nameRunes || got.Hue != "teal" || got.Look != "persona-robot" || got.Photo != small ||
		got.Team != "Billing "+strings.Repeat("s", nameRunes-8) {
		t.Errorf("profile: %+v", got)
	}
	got = theirProfile(assistantwire.RoomProfile{Name: "B", Hue: "pinkish", Look: "A look", Photo: photo(t, photoSide+1), AssistantPhoto: "https://example.com/avatar.jpg"})
	if got.Hue != "" || got.Look != "" || got.Photo != "" || got.AssistantPhoto != "" {
		t.Errorf("refused: %+v", got)
	}
	for _, bad := range []string{"data:image/png;base64,AAAA", photoURLHead + "not base64", photoURLHead + base64.StdEncoding.EncodeToString([]byte("not a jpeg")),
		photoURLHead + strings.Repeat("A", 1<<20)} {
		if _, ok := photoData(bad); ok {
			t.Errorf("a photo: %.40s", bad)
		}
	}
	if theirNow("asking") != "asking" || theirNow("sleeping") != "" {
		t.Error("now")
	}

	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	line := func(kind, body string, at time.Time) assistantwire.RoomLine {
		return assistantwire.RoomLine{ID: "line_0123456789abcdef01234567", Kind: kind, Body: json.RawMessage(body), At: at}
	}
	for _, c := range []struct {
		kind, body, want string
	}{
		{"said", `{"text":"  hi\u0000 there\n ","decided":true,"x":1}`, `{"text":"hi there","decided":true}`},
		{"said", `{"text":"   "}`, ""},
		{"said", `{"text":7}`, ""},
		{"said", `null`, ""},
		{"task", `{"card":"card_0123456789abcdef01234567","title":"a\nb","state":"paused","x":1}`, `{"card":"card_0123456789abcdef01234567","title":"a b","state":"paused"}`},
		{"task", `{"card":"card_1","title":"a","state":"done"}`, ""},
		{"event", `{"what":"stopped","x":1}`, `{"what":"stopped"}`},
		{"event", `{"what":"Stopped!"}`, ""},
		{"poll_v2", `{"q":"?","n":12345678901234567890}`, `{"q":"?","n":12345678901234567890}`},
		{"poll_v2", `"text"`, ""},
	} {
		l, ok := theirLine(line(c.kind, c.body, now), now)
		if got := string(l.Body); ok != (c.want != "") || ok && got != c.want {
			t.Errorf("%s %s: %q %v", c.kind, c.body, got, ok)
		}
	}
	if l, _ := theirLine(line("said", `{"text":"x"}`, now.Add(time.Hour)), now); !l.At.Equal(now) {
		t.Errorf("a time from the future: %v", l.At)
	}
	if l, _ := theirLine(line("said", `{"text":"x"}`, time.Time{}), now); !l.At.Equal(now) {
		t.Errorf("no time: %v", l.At)
	}
	early := now.Add(-time.Hour)
	if l, _ := theirLine(line("said", `{"text":"x"}`, early), now); !l.At.Equal(early) {
		t.Errorf("an earlier time: %v", l.At)
	}
}

// Both sides of a handshake come to the same key and four words, and another nonce, room or side to others.
func TestTheWords(t *testing.T) {
	host, caller := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	key, words := secrets(host, caller, "room_1", us, them)
	again, same := secrets(host, caller, "room_1", us, them)
	if len(key) != 64 || len(words) != 4 || key != again || !slices.Equal(words, same) {
		t.Fatalf("key %q, words %v", key, words)
	}
	for _, other := range [][]string{
		second(secrets(caller, host, "room_1", us, them)),
		second(secrets(host, caller, "room_2", us, them)),
		second(secrets(host, caller, "room_1", them, us)),
	} {
		if slices.Equal(words, other) {
			t.Errorf("the same words: %v", other)
		}
	}
	if len(commitment(caller)) != 64 || commitment(caller) == commitment(host) {
		t.Error("commitment")
	}
	if len(wordList) != 256 || len(slices.Compact(slices.Sorted(slices.Values(wordList)))) != 256 {
		t.Errorf("the list: %d words", len(wordList))
	}
}

func second(_ string, words []string) []string { return words }

func TestInvitations(t *testing.T) {
	inv := assistantwire.RoomInvitation{V: 1, Addresses: []string{"https://hub.example.com", "https://hub.example.com:8443"},
		Pin: base64.RawURLEncoding.EncodeToString(make([]byte, sha256.Size)), Room: "room_0123456789abcdef01234567",
		Credential: "pst_abc", Manager: "assistant"}
	text := writeInvitation(inv)
	if got, err := readInvitation("Paste this: " + text + " thanks"); err != nil || !reflect.DeepEqual(got, inv) {
		t.Fatalf("read: %+v %v", got, err)
	}
	with := func(change func(*assistantwire.RoomInvitation)) string {
		c := inv
		change(&c)
		return writeInvitation(c)
	}
	for text, code := range map[string]string{
		"hello":               "room_invitation",
		"persona-connect:!!!": "room_invitation",
		with(func(i *assistantwire.RoomInvitation) { i.V = 2 }):                    "room_invitation",
		with(func(i *assistantwire.RoomInvitation) { i.Room = "room_1" }):          "room_invitation",
		with(func(i *assistantwire.RoomInvitation) { i.Credential = "" }):          "room_invitation",
		with(func(i *assistantwire.RoomInvitation) { i.Credential = "a b" }):       "room_invitation",
		with(func(i *assistantwire.RoomInvitation) { i.Pin = "not a key" }):        "room_invitation",
		with(func(i *assistantwire.RoomInvitation) { i.Addresses = nil }):          "room_address",
		with(func(i *assistantwire.RoomInvitation) { i.Addresses = []string{""} }): "room_address",
	} {
		if _, err := readInvitation(text); CodeOf(err) != code {
			t.Errorf("%s: %v, want %s", text, err, code)
		}
	}
	// What somebody else can reach, and never http when https is offered.
	for _, c := range []struct{ given, kept []string }{
		{[]string{"http://127.0.0.1:8443", "https://hub.example.com/", "https://hub.example.com"}, []string{"https://hub.example.com"}},
		{[]string{"http://192.0.2.7:8080", "http://hub.example.com/x/"}, []string{"http://192.0.2.7:8080", "http://hub.example.com/x"}},
		{[]string{"http://hub.example.com", "HTTPS://[2001:db8::7]:8443"}, []string{"https://[2001:db8::7]:8443"}},
		{[]string{"https://a.example.com", "https://b.example.com", "https://c.example.com", "https://d.example.com", "https://e.example.com"},
			[]string{"https://a.example.com", "https://b.example.com", "https://c.example.com", "https://d.example.com"}},
		{[]string{"ftp://x", "https://", "http://localhost:8080", "http://a.localhost", "http://127.0.0.1", "http://[::1]:80", "http://[::ffff:127.0.0.1]",
			"http://0.0.0.0", "http://[fe80::1]", "http://[fe80::1%25eth0]", "https://user@hub.example.com"}, nil},
	} {
		kept, err := reachable(c.given)
		if !slices.Equal(kept, c.kept) || (err == nil) != (c.kept != nil) {
			t.Errorf("%q: kept %q (%v), want %q", c.given, kept, err, c.kept)
		}
	}
}

func TestABudgetFillsAgain(t *testing.T) {
	var a allowance
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	if got := a.take(now, 7, 5, 2); got != 5 {
		t.Fatalf("a burst: %d", got)
	}
	if got := a.take(now, 1, 5, 2); got != 0 {
		t.Fatalf("empty: %d", got)
	}
	if got := a.take(now.Add(time.Second), 7, 5, 2); got != 2 {
		t.Fatalf("a second later: %d", got)
	}
	if got := a.take(now.Add(time.Hour), 7, 5, 2); got != 5 {
		t.Fatalf("never over the burst: %d", got)
	}
}

// The largest half a side can compose: a full budget of lines and of group facts and pictures, our own picture, and
// every group two sides may share with everybody in it at work. The route takes it, or the caller would send it again
// and again.
func TestTheLargestHalfFitsTheRoute(t *testing.T) {
	// A small JPEG padded to the most a picture may weigh: only its header is read.
	small, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(photo(t, 16), photoURLHead))
	if err != nil {
		t.Fatal(err)
	}
	picture := photoURLHead + base64.StdEncoding.EncodeToString(append(small, make([]byte, photoBytes-len(small))...))
	name := strings.Repeat("\U0001F642", nameRunes)
	me := assistantwire.RoomProfile{Name: name, Assistant: name, Team: name, Hue: "purple", Look: "persona-glasses", Photo: picture, AssistantPhoto: picture}
	text, _ := json.Marshal(assistantwire.RoomSaidBody{Text: strings.Repeat("x", assistantwire.RoomCallBytes/assistantwire.RoomCallLines-20)})
	side := func(i int) string { return fmt.Sprintf("side_%024x", i) }
	var lines []roomstore.Line
	for i := range assistantwire.RoomCallLines {
		lines = append(lines, roomstore.Line{ID: fmt.Sprintf("line_%024x", i), Seq: int64(i + 1), Side: side(i % 20), Kind: "said",
			Assistant: true, Body: text, At: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)})
	}
	h := half{mine: side(0), key: strings.Repeat("a", 64), me: &me, agreed: true,
		frames: []frame{{room: fmt.Sprintf("room_%024x", 0), have: 1 << 40, now: "checking", lines: lines}}}
	others := make([]assistantwire.RoomNow, assistantwire.RoomGroupMax-1)
	for i := range others {
		others[i] = assistantwire.RoomNow{Side: side(i + 1), Doing: assistantwire.RoomThinking}
	}
	for g := range assistantwire.RoomGroupsMax {
		h.frames = append(h.frames, frame{room: fmt.Sprintf("room_%024x", g+1), have: 1 << 40, now: "checking", others: others})
	}
	news := &assistantwire.RoomGroup{Name: name, Sides: []string{side(0), side(1)}}
	for i := range assistantwire.RoomProfileBytes / len(profileJSON(me)) {
		news.People = append(news.People, assistantwire.RoomMember{Side: side(i), RoomProfile: me})
	}
	h.frames[1].group = news
	raw, err := json.Marshal(compose(h, func(string) string { return "" }))
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > syncBody {
		t.Fatalf("a half of %d bytes; the route takes %d", len(raw), syncBody)
	}
}
