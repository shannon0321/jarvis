package rooms_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/jpeg"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomstest"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// party is Alice with Bob, Carol, Dan and Eve, each connected with her: Alice's invitations made her links with Bob and
// Carol, theirs made those with Dan and Eve. The group is Alice's, with all of them.
type party struct {
	t                           *testing.T
	n                           *roomstest.Net
	alice, bob, carol, dan, eve *roomstest.Side
	links                       map[*roomstest.Side]string
	group                       string
}

func five(t *testing.T) *party {
	t.Helper()
	t.Parallel()
	n := roomstest.New(t)
	p := &party{t: t, n: n, alice: n.Side("Alice", "Friday"), bob: n.Side("Bob", "Kira"), carol: n.Side("Carol", "Otto"),
		dan: n.Side("Dan", "Echo"), eve: n.Side("Eve", "Milo"), links: map[*roomstest.Side]string{}}
	p.links[p.bob] = n.Connect(p.alice, p.bob)
	p.links[p.carol] = n.Connect(p.alice, p.carol)
	p.links[p.dan] = n.Connect(p.dan, p.alice)
	p.links[p.eve] = n.Connect(p.eve, p.alice)
	p.group = p.alice.Group("Rollout tonight", p.bob, p.carol, p.dan, p.eve)
	n.Sync()
	return p
}

// bigPhoto is a picture of nearly 32 kB as a data URL, a different one for each n.
func bigPhoto(t *testing.T, n int) string {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, 256, 256))
	rng := rand.New(rand.NewPCG(uint64(n), 1))
	for i := range img.Pix {
		img.Pix[i] = uint8(rng.IntN(256))
	}
	var buf bytes.Buffer
	for quality := 95; quality > 0; quality -= 5 {
		buf.Reset()
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
			t.Fatal(err)
		}
		if buf.Len() <= 32<<10 {
			return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
		}
	}
	t.Fatal("no picture is small enough")
	return ""
}

func TestBothPhotosReachTheGroupAndOnlyCurrentPhotosAreServed(t *testing.T) {
	p := five(t)
	owner := bigPhoto(t, 1)
	p.carol.Profile.Photo = owner
	p.carol.Profile.Look = "persona-glasses"
	var previous string
	for _, picture := range []string{bigPhoto(t, 2), bigPhoto(t, 3), ""} {
		p.carol.Profile.AssistantPhoto = picture
		p.n.Advance(time.Minute)
		p.n.Sync()
		direct := row(t, p.alice, p.links[p.carol]).People[1]
		members := row(t, p.bob, p.group).People
		i := slices.IndexFunc(members, func(person assistantwire.RoomPerson) bool { return person.Name == "Carol" })
		if i < 0 || members[i] != direct || direct.Look != "persona-glasses" || (direct.AssistantPhoto == "") != (picture == "") {
			t.Fatalf("direct and group profiles differ: %+v, %+v", direct, members)
		}
		path := "/api/v1/rooms/" + p.group + "/photos/"
		for hash, want := range map[string]string{direct.Photo: owner, direct.AssistantPhoto: picture} {
			if want == "" {
				continue
			}
			status, _, raw := p.bob.Route("GET", path+hash, nil)
			if status != 200 || "data:image/jpeg;base64,"+base64.StdEncoding.EncodeToString(raw) != want {
				t.Fatalf("wrong photo for %s, status %d", hash, status)
			}
		}
		if previous != "" {
			if status, _, _ := p.bob.Route("GET", path+previous, nil); status != 404 {
				t.Fatalf("superseded photo returned %d", status)
			}
		}
		previous = direct.AssistantPhoto
	}
}

func (p *party) all() []*roomstest.Side {
	return []*roomstest.Side{p.alice, p.bob, p.carol, p.dan, p.eve}
}

// say is from's owner's line, past its five seconds and everywhere.
func (p *party) say(from *roomstest.Side, text string) {
	p.t.Helper()
	from.Say(p.group, text)
	p.n.Advance(6 * time.Second)
	p.n.Sync()
}

// send is from's assistant's line, everywhere.
func (p *party) send(from *roomstest.Side, text string) rooms.Said {
	p.t.Helper()
	said, err := from.Domain.Send(context.Background(), rooms.Say{Room: p.group, Text: text})
	if err != nil {
		p.t.Fatal(err)
	}
	p.n.Sync()
	return said
}

func (p *party) ask(from *roomstest.Side, in rooms.Asking) rooms.Confirm {
	p.t.Helper()
	in.Room = p.group
	out, err := from.Domain.Ask(context.Background(), in)
	if err != nil {
		p.t.Fatal(err)
	}
	p.n.Sync()
	return out
}

func (p *party) answer(from *roomstest.Side, in rooms.Answering) rooms.Confirm {
	p.t.Helper()
	in.Room = p.group
	out, err := from.Domain.Answer(context.Background(), in)
	if err != nil {
		p.t.Fatal(err)
	}
	p.n.Sync()
	return out
}

// turns counts the turns each side was told of the group.
func (p *party) turns() map[*roomstest.Side]int {
	out := map[*roomstest.Side]int{}
	for _, s := range p.all() {
		out[s] = len(s.Turns(p.group))
	}
	return out
}

// woken are the sides told something of the group since before.
func (p *party) woken(before map[*roomstest.Side]int) (names []string) {
	for _, s := range p.all() {
		if len(s.Turns(p.group)) > before[s] {
			names = append(names, s.Name)
		}
	}
	return names
}

// last is the last turn s was told of the group.
func (p *party) last(s *roomstest.Side) rooms.Turn {
	p.t.Helper()
	turns := s.Turns(p.group)
	if len(turns) == 0 {
		p.t.Fatalf("%s was told nothing", s.Name)
	}
	return turns[len(turns)-1]
}

// asked is what the page of s shows of the question line.
func (p *party) asked(s *roomstest.Side, line string) assistantwire.RoomAskState {
	p.t.Helper()
	for _, l := range s.Lines(p.group) {
		if l.ID == line && l.Ask != nil {
			return *l.Ask
		}
	}
	p.t.Fatalf("%s has no question %s", s.Name, line)
	return assistantwire.RoomAskState{}
}

// same checks that every side of all reads the group's lines alike.
func (p *party) same(all []*roomstest.Side, want ...string) {
	p.t.Helper()
	for _, s := range all {
		if got := said(p.t, s, p.group); !slices.Equal(got, want) {
			p.t.Fatalf("%s reads:\n%s\nwant:\n%s", s.Name, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}
}

// The group reaches everybody, also over the links its host joined by their invitation: the same name, people and lines.
func TestAGroupReachesEverybody(t *testing.T) {
	p := five(t)
	for _, s := range p.all() {
		row := row(t, s, p.group)
		var names []string
		for _, person := range row.People {
			names = append(names, person.Name)
		}
		slices.Sort(names)
		if row.Name != "Rollout tonight" || row.State != "open" || !slices.Equal(names, []string{"Alice", "Bob", "Carol", "Dan", "Eve"}) ||
			row.People[0].Name != s.Name || row.Agreed != nil || row.Words != nil || row.Groups {
			t.Fatalf("%s: %+v", s.Name, row)
		}
		hostName := ""
		for _, person := range row.People {
			if person.Side == row.Host {
				hostName = person.Name
			}
		}
		if hostName != "Alice" {
			t.Fatalf("%s: host %q", s.Name, hostName)
		}
		// Each was told once: of the conversation to make.
		if turns := s.Turns(p.group); len(turns) != 1 || turns[0].Session != "" || !turns[0].Room.Group() || len(turns[0].Room.Others) != 4 {
			t.Fatalf("%s: turns %+v", s.Name, turns)
		}
	}
	p.same(p.all(), "01 Alice: started")
	// Who has no chat of their own with each other: Bob with Carol, Dan and Eve.
	unlinked := p.last(p.bob).Room.Unlinked
	others := []string{p.alice.SideOf(p.carol), p.alice.SideOf(p.dan), p.alice.SideOf(p.eve)}
	slices.Sort(unlinked)
	slices.Sort(others)
	if !slices.Equal(unlinked, others) {
		t.Fatalf("unlinked: %v, want %v", unlinked, others)
	}
}

// The evening: Friday asks everybody, two assistants answer by themselves and two ask their owners; the host closes the
// question and everybody reads the same agreement.
func TestAQuestionToEverybody(t *testing.T) {
	p := five(t)
	p.say(p.alice, "SG database change tonight at 22:00. Does anything speak against it?")
	before := p.turns()
	out := p.ask(p.alice, rooms.Asking{Question: "Can the change start tonight at 22:00?", IfYes: "Start at 22:00"})
	if out.Line == "" || out.Seq == 0 || len(out.Question.Missing) != 4 || out.Question.Over || !out.Question.Mine || out.Stopped {
		t.Fatalf("asked: %+v", out)
	}
	if got := p.woken(before); !slices.Equal(got, []string{"Bob", "Carol", "Dan", "Eve"}) {
		t.Fatalf("woken by the question: %v", got)
	}
	for _, s := range []*roomstest.Side{p.bob, p.carol, p.dan, p.eve} {
		turn := p.last(s)
		if len(turn.Questions) != 1 || !turn.Questions[0].Waits || turn.Questions[0].By.Assistant != "Friday" ||
			turn.Questions[0].Text != "Can the change start tonight at 22:00?" || turn.Owner != nil {
			t.Fatalf("%s: %+v", s.Name, turn)
		}
	}
	before = p.turns()
	p.answer(p.bob, rooms.Answering{Ask: out.Line, Yes: true})
	p.answer(p.carol, rooms.Answering{Ask: out.Line, Yes: true, Note: "After the backup."})
	p.answer(p.dan, rooms.Answering{Ask: out.Line, Yes: true, Person: true})
	if got := p.woken(before); got != nil {
		t.Fatalf("woken by answers: %v", got)
	}
	if state := p.asked(p.eve, out.Line); state.Over || len(state.Answers) != 3 || len(state.Missing) != 1 {
		t.Fatalf("before the last answer: %+v", state)
	}
	p.answer(p.eve, rooms.Answering{Ask: out.Line, Yes: true, Person: true})
	for _, s := range p.all() {
		state := p.asked(s, out.Line)
		if !state.Over || !state.Agreed || len(state.Answers) != 4 || len(state.Missing) != 0 {
			t.Fatalf("%s: %+v", s.Name, state)
		}
		if top := s.Page(p.group).Top; top == nil || top.Ask != out.Line || top.Text != "Start at 22:00" || top.All != 0 {
			t.Fatalf("%s: agreed %+v", s.Name, top)
		}
	}
	// The host says once that it is over, and only the asker is told.
	p.same(p.all(), "01 Alice: started", "02 Alice: SG database change tonight at 22:00. Does anything speak against it?",
		"03 Friday: Can the change start tonight at 22:00?", "08 Alice: closed")
	if got := p.woken(before); !slices.Equal(got, []string{"Alice"}) {
		t.Fatalf("woken at the end: %v", got)
	}
	turn := p.last(p.alice)
	if len(turn.Questions) != 1 || !turn.Questions[0].Over || !turn.Questions[0].Agreed || len(turn.Questions[0].Answers) != 4 || turn.Owner != nil {
		t.Fatalf("the asker: %+v", turn)
	}
	notes := turn.Questions[0].Answers
	if notes[1].By.Name != "Carol" || notes[1].Note != "After the backup." || notes[1].Person || !notes[2].Person {
		t.Fatalf("answers: %+v", notes)
	}
	// A question that is over takes no answer.
	late, err := p.bob.Domain.Answer(context.Background(), rooms.Answering{Room: p.group, Ask: out.Line, Yes: false})
	if err != nil || late.Line != "" || !late.Question.Over || !late.Question.Agreed {
		t.Fatalf("late: %+v %v", late, err)
	}
}

// A line of a person that names nobody wakes only their own assistant; a name wakes the named one's.
func TestWhoALineWakes(t *testing.T) {
	p := five(t)
	before := p.turns()
	p.say(p.alice, "Anyone still awake?")
	if got := p.woken(before); !slices.Equal(got, []string{"Alice"}) {
		t.Fatalf("a remark woke %v", got)
	}
	if len(p.bob.Notified) != 0 {
		t.Fatalf("Bob was pushed a remark: %+v", p.bob.Notified)
	}
	before = p.turns()
	p.say(p.alice, "Kira, can you check the logs?")
	if got := p.woken(before); !slices.Equal(got, []string{"Alice", "Bob"}) {
		t.Fatalf("a line for Kira woke %v", got)
	}
	before = p.turns()
	out := p.send(p.alice, "Otto and Eve: two things for you.")
	if got := p.woken(before); !slices.Equal(got, []string{"Carol", "Eve"}) {
		t.Fatalf("a line for Otto and Eve woke %v", got)
	}
	wakes := []string{}
	for _, m := range out.Wakes {
		wakes = append(wakes, m.Name)
	}
	if !slices.Equal(wakes, []string{"Otto", "Eve"}) || out.Stopped {
		t.Fatalf("Friday was told it wakes %v (stopped %v)", wakes, out.Stopped)
	}
	before = p.turns()
	out = p.send(p.alice, "Done with that.")
	if got := p.woken(before); got != nil || out.Wakes != nil {
		t.Fatalf("a line for nobody woke %v, says %v", got, out.Wakes)
	}
	// A person's own push names our owner.
	p.say(p.bob, "Carol, are you there?")
	if got := len(p.carol.Notified); got != 1 {
		t.Fatalf("Carol was pushed %d lines", got)
	}
	if got := len(p.alice.Notified); got != 0 {
		t.Fatalf("Alice was pushed %d lines", got)
	}
}

// A question that not everybody answers is over when its time has run out, and says who is missing.
func TestAQuestionThatRunsOut(t *testing.T) {
	p := five(t)
	before := p.turns()
	out := p.ask(p.bob, rooms.Asking{Question: "Who takes the rollback?", People: []string{p.alice.SideOf(p.carol), p.alice.SideOf(p.dan)}, Hours: 1})
	if got := p.woken(before); !slices.Equal(got, []string{"Carol", "Dan"}) || len(out.Question.Missing) != 2 {
		t.Fatalf("woken %v, missing %+v", got, out.Question.Missing)
	}
	p.answer(p.carol, rooms.Answering{Ask: out.Line, Yes: false, Note: "Not me."})
	before = p.turns()
	p.n.Advance(59 * time.Minute)
	p.n.Sync()
	if p.asked(p.bob, out.Line).Over {
		t.Fatal("over too early")
	}
	p.n.Advance(2 * time.Minute)
	p.n.Sync()
	for _, s := range p.all() {
		state := p.asked(s, out.Line)
		if !state.Over || state.Agreed || len(state.Answers) != 1 || !slices.Equal(state.Missing, []string{p.alice.SideOf(p.dan)}) {
			t.Fatalf("%s: %+v", s.Name, state)
		}
	}
	if got := p.woken(before); !slices.Equal(got, []string{"Bob"}) {
		t.Fatalf("woken at the end: %v", got)
	}
	q := p.last(p.bob).Questions
	if len(q) != 1 || len(q[0].Missing) != 1 || q[0].Missing[0].Name != "Dan" || q[0].Answers[0].Note != "Not me." {
		t.Fatalf("the asker: %+v", q)
	}
}

// Nothing private crosses, and a member hears nothing of another member but their profile and what they write in the
// group: not their hub, their link, their keys or their conversations.
func TestAGroupKeepsTheRest(t *testing.T) {
	p := five(t)
	carol := p.carol
	carol.Tell = func(turn rooms.Turn) (string, error) { return "zzmarkzz-session-of-carol", nil }
	carol.Configure = func(d *rooms.Dependencies) {
		d.Judge = func(_ context.Context, draft rooms.Draft) rooms.Slip {
			if strings.Contains(draft.Text, "zzmarkzz") {
				return rooms.Private
			}
			return rooms.Fine
		}
	}
	carol.Start()
	p.say(carol, "zzmarkzz-held is for my assistant only")
	p.say(carol, "Carol here.")
	if err := carol.Domain.Task(context.Background(), rooms.Card{Room: p.group, Todo: "zzmarkzz-todo", Title: "Check the plan", State: "working"}); err != nil {
		t.Fatal(err)
	}
	p.n.Sync()
	if _, err := carol.Domain.Send(context.Background(), rooms.Say{Room: p.group, Text: "zzmarkzz-shown first", ShowFirst: true}); err != nil {
		t.Fatal(err)
	}
	p.n.Sync()
	for _, message := range p.n.Wire {
		if strings.Contains(message, "zzmarkzz") {
			t.Fatalf("crossed: %s", message)
		}
	}
	if got := said(t, carol, p.group); !slices.ContainsFunc(got, func(l string) bool { return strings.Contains(l, "zzmarkzz-held") }) {
		t.Fatalf("the marker never was there: %v", got)
	}
	// What Bob's link carries says nothing of Carol's hub, link or conversations.
	bobs := p.n.Messages(p.links[p.bob])
	for _, secret := range []string{"carol.example.com", p.links[p.carol], "credential-" + p.links[p.carol], "session-Carol"} {
		for _, message := range bobs {
			if strings.Contains(message, secret) {
				t.Fatalf("Bob's link carries %q: %s", secret, message)
			}
		}
	}
	if !slices.ContainsFunc(bobs, func(m string) bool { return strings.Contains(m, "Carol here.") }) {
		t.Fatal("Carol's line never crossed Bob's link")
	}
}

// A side that is off for an hour catches up, each line once, also when the host restarted meanwhile.
func TestCatchingUp(t *testing.T) {
	p := five(t)
	p.bob.Off, p.eve.Off = true, true
	p.say(p.alice, "Bob and Eve are away.")
	p.send(p.carol, "Noted.")
	p.alice.Start()
	p.n.Advance(time.Hour)
	p.say(p.dan, "Still on.")
	p.send(p.alice, "Yes.")
	p.bob.Off, p.eve.Off = false, false
	p.n.Sync()
	p.same(p.all(), "01 Alice: started", "02 Alice: Bob and Eve are away.", "03 Otto: Noted.", "04 Dan: Still on.", "05 Friday: Yes.")
	// Everybody restarts: nothing comes twice, and nothing is told again.
	before := p.turns()
	for _, s := range p.all() {
		s.Start()
	}
	p.n.Sync()
	p.same(p.all(), "01 Alice: started", "02 Alice: Bob and Eve are away.", "03 Otto: Noted.", "04 Dan: Still on.", "05 Friday: Yes.")
	if got := p.woken(before); got != nil {
		t.Fatalf("told again: %v", got)
	}
}

// The twelfth line assistants write since a person's wakes nobody, and the host's note that they stopped stands last,
// once, until a person writes. A question that is the twelfth waits for that too; a person's line wakes whom it asks,
// not whom a silenced line named.
func TestTheAssistantsStopInAGroup(t *testing.T) {
	p := five(t)
	all := p.all()
	// eleven are the assistants' first eleven lines after a person's; the last names Friday.
	eleven := func() {
		t.Helper()
		for i := range 10 {
			if _, err := all[i%5].Domain.Send(context.Background(), rooms.Say{Room: p.group, Text: "Line " + string(rune('a'+i)) + "."}); err != nil {
				t.Fatal(err)
			}
		}
		p.n.Sync()
		before := p.turns()
		if out := p.send(p.bob, "Friday, the eleventh."); out.Stopped {
			t.Fatalf("the eleventh is silent: %+v", out)
		}
		if got := p.woken(before); !slices.Equal(got, []string{"Alice"}) {
			t.Fatalf("the eleventh woke %v", got)
		}
	}
	// note checks that everybody reads the note once for each stretch, last and right after the twelfth line.
	note := func(stretches int, twelfth string) {
		t.Helper()
		for _, s := range all {
			lines := said(t, s, p.group)
			stopped := 0
			for _, l := range lines {
				if strings.HasSuffix(l, ": stopped") {
					stopped++
				}
			}
			n := len(lines)
			if stopped != stretches || !strings.HasSuffix(lines[n-1], ": stopped") || !strings.HasSuffix(lines[n-2], twelfth) {
				t.Fatalf("%s reads %v", s.Name, lines)
			}
		}
	}

	p.say(p.alice, "Sort it out among yourselves.")
	eleven()
	before := p.turns()
	out := p.send(p.carol, "Kira, the twelfth.")
	if got := p.woken(before); got != nil || !out.Stopped || out.Wakes != nil {
		t.Fatalf("the twelfth woke %v: %+v", got, out)
	}
	note(1, ": Kira, the twelfth.")
	// A remark wakes nobody a silenced line named: only its writer's own assistant.
	before = p.turns()
	p.say(p.dan, "Carry on tomorrow.")
	if got := p.woken(before); !slices.Equal(got, []string{"Dan"}) {
		t.Fatalf("after a person's line: %v", got)
	}

	// A question as the twelfth waits for a person as well.
	eleven()
	before = p.turns()
	asked := p.ask(p.alice, rooms.Asking{Question: "Who takes it?", People: []string{p.alice.SideOf(p.eve)}})
	if got := p.woken(before); got != nil || !asked.Stopped {
		t.Fatalf("the question as twelfth woke %v: %+v", got, asked)
	}
	note(2, ": Who takes it?")
	before = p.turns()
	p.say(p.dan, "Back at it.")
	if got := p.woken(before); !slices.Equal(got, []string{"Dan", "Eve"}) {
		t.Fatalf("after a person's line: %v", got)
	}
}
