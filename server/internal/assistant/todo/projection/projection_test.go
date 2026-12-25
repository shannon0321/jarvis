package projection

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The projection stays pure: no IO and no clock, and nothing of the
// manager, so the same facts always give the same view and the hub's contract types are all it shares. The standard
// library it may use is listed, so a package that reads the disk, the network or randomness never gets in unnoticed.
func TestProjectionStaysPure(t *testing.T) {
	allowed := []string{"cmp", "errors", "fmt", "maps", "reflect", "regexp", "slices", "sort", "strconv", "strings",
		"sync", "time", "unicode/utf8", "github.com/shannon0321/jarvis/server/internal/proto",
		"github.com/shannon0321/jarvis/server/internal/assistantwire"}
	clock := []string{"Now", "Since", "Until", "Sleep", "After", "AfterFunc", "Tick", "NewTimer", "NewTicker", "LoadLocation"}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		timeAs := ""
		for _, imp := range f.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if !slices.Contains(allowed, path) {
				t.Errorf("%s imports %s: the projection reads only its facts (the listed standard library, proto and "+
					"assistantwire)", name, path)
			}
			if path == "time" {
				timeAs = "time"
				if imp.Name != nil {
					timeAs = imp.Name.Name
				}
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if id, ok := sel.X.(*ast.Ident); ok && timeAs != "" && id.Name == timeAs && slices.Contains(clock, sel.Sel.Name) {
					t.Errorf("%s: time.%s: the caller passes now", fset.Position(sel.Pos()), sel.Sel.Name)
				}
			}
			return true
		})
	}
}

// testNow is the moment the tests below read their to-dos at; hours(h) is h hours from it.
var testNow = time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)

func hours(h int) time.Time { return testNow.Add(time.Duration(h) * time.Hour) }

func at(t time.Time) *time.Time { return &t }

// askingStep is a step whose run waits on the owner, and its parent.
func askingStep(parentDone *time.Time) (parent, step Facts) {
	parent = Facts{ID: "todo_p", Title: "Plan the trip", CreatedAt: hours(-30), UpdatedAt: hours(-30), DoneAt: parentDone,
		Origin: "conv_main", Agents: []Agent{}}
	step = Facts{ID: "todo_s", Title: "Pick the hotel", CreatedAt: hours(-29), UpdatedAt: hours(-29), PartOf: "todo_p",
		Agents:   []Agent{{MachineID: "m1", SessionID: "s1", Title: "Hotel pick"}},
		Sessions: []proto.Session{{MachineID: "m1", SessionID: "s1", State: proto.StateNeedsYou, StateSince: hours(-1)}}}
	return parent, step
}

func TestNestedStepsCountLeavesAndExposeOwnerAction(t *testing.T) {
	group, ask := askingStep(nil)
	group.PartOf = "todo_root"
	root := Facts{ID: group.PartOf, Title: "Release", Origin: "conv_main", UpdatedAt: hours(-4)}
	work := Facts{ID: "todo_work", PartOf: group.ID, Origin: root.Origin,
		Agents:   []Agent{{MachineID: "demo", SessionID: "run"}},
		Sessions: []proto.Session{{MachineID: "demo", SessionID: "run", State: proto.StateWorking, StateSince: hours(-1)}}}
	done := Facts{ID: "todo_done", PartOf: group.ID, DoneAt: at(hours(-2))}
	list := []Facts{root, group, ask, work, done}
	views := Views(list, testNow)
	for _, view := range views[:2] {
		if view.Steps == nil || view.Steps.Total != 3 || view.Steps.Done != 1 || view.Steps.Running != 1 {
			t.Fatalf("nested progress: %+v", view.Steps)
		}
	}
	if c := Counts(list, views); c.Open != 2 || c.NeedsYou != 1 || c.InProgress != 1 {
		t.Fatalf("nested counts: %+v", c)
	}
	list[1].DoneAt = at(hours(-1))
	if steps := Views(list, testNow)[0].Steps; steps.Done != 3 || steps.Total != 3 || steps.Running != 0 {
		t.Fatalf("a closed topic counts its leaves as done: %+v", steps)
	}
}

// A closed parent stays done whatever its steps do (6.2 invariant 1), and its open step is a row of its own then:
// counted, where an open parent carries it and counts once.
func TestClosedParentKeepsItsStepsApart(t *testing.T) {
	parent, step := askingStep(at(hours(-2)))
	list := []Facts{parent, step}
	views := Views(list, testNow)
	if v := views[0]; v.Phase != assistantwire.TodoPhaseDone || v.Section != assistantwire.TodoListSectionJustFinished ||
		v.Steps == nil || v.Steps.Total != 1 || v.Steps.Done != 0 || len(v.Asks) != 0 {
		t.Fatalf("closed parent: %+v", v)
	}
	if c := Counts(list, views); c.NeedsYou != 1 || c.Open != 1 || c.Sections["just_finished"] != 1 {
		t.Fatalf("a closed parent's asking step counts %+v", c)
	}

	parent.DoneAt = nil
	list = []Facts{parent, step}
	views = Views(list, testNow)
	v := views[0]
	if v.Section != assistantwire.TodoListSectionNeedsYou || v.Reason != assistantwire.TodoReasonAgentAsks ||
		v.Line == nil || v.Line.Args["step"] != "Pick the hotel" || len(v.Asks) != 1 ||
		v.Asks[0].ID != "step:todo_s/run:m1/s1@"+hours(-1).Format(time.RFC3339Nano) {
		t.Fatalf("open parent: %+v (line %+v)", v, v.Line)
	}
	if c := Counts(list, views); c.NeedsYou != 1 || c.Open != 1 || c.Sections["needs_you"] != 1 {
		t.Fatalf("an open parent and its asking step count %+v", c)
	}
}

// An open parent carries the manager's closeout state on its step count. A closed parent carries none.
func TestFinishedStepsCarryTheCloseoutState(t *testing.T) {
	parent, step := askingStep(at(hours(-2)))
	done := hours(-1)
	step.DoneAt = &done
	parent.DoneAt, parent.Closeout = nil, "closing"
	if v := Views([]Facts{parent, step}, testNow)[0]; v.Steps == nil || v.Steps.Done != 1 || v.Steps.Closeout != "closing" {
		t.Fatalf("finished steps: %+v", v.Steps)
	}
	step.DoneAt, parent.Closeout = nil, ""
	if v := Views([]Facts{parent, step}, testNow)[0]; v.Steps == nil || v.Steps.Closeout != "" {
		t.Fatalf("an open step: %+v", v.Steps)
	}
	step.DoneAt, parent.DoneAt, parent.Closeout = &done, &done, "closing"
	if v := Views([]Facts{parent, step}, testNow)[0]; v.Steps == nil || v.Steps.Closeout != "" {
		t.Fatalf("a closed parent: %+v", v.Steps)
	}
}

// A request whose steps are all closed, one accepted with its work merged but not live (closeout holding), waits on
// that delivery outside: Waiting with the delivering reason, its line naming the step and its gate the step's pull
// request, counted open and in progress; once the hub no longer holds it, it is a plain To do again.
func TestHoldingRequestWaitsOnItsStepsDelivery(t *testing.T) {
	parent, step := askingStep(at(hours(-2)))
	done := hours(-1)
	step.DoneAt, step.DoneBy, step.PRURL = &done, doneByReview, "https://github.com/example/app/pull/9"
	step.Delivery = &Delivery{State: deliveryMerged, At: done}
	parent.DoneAt, parent.Closeout = nil, closeoutHolding
	list := []Facts{parent, step}
	views := Views(list, testNow)
	v := views[0]
	if v.Section != assistantwire.TodoListSectionWaiting || v.Reason != assistantwire.TodoReasonDelivering ||
		v.NextActor != assistantwire.TodoNextActorExternal || v.Line == nil || v.Line.Args["step"] != step.Title ||
		v.Gate == nil || v.Gate.Link != step.PRURL || v.Steps == nil || v.Steps.Closeout != closeoutHolding {
		t.Fatalf("holding request: %+v (line %+v, gate %+v)", v, v.Line, v.Gate)
	}
	if c := Counts(list, views); c.Open != 1 || c.InProgress != 1 || c.Sections["waiting"] != 1 {
		t.Fatalf("a holding request counts %+v", c)
	}
	parent.Closeout = ""
	if v := Views([]Facts{parent, step}, testNow)[0]; v.Section != assistantwire.TodoListSectionTodo {
		t.Fatalf("no longer holding: %+v", v)
	}
}

// A part of a list reads a failed start as the whole list does once Superseded, worked out over the whole list, is set
// on it: the continuation that finished need not be in the part.
func TestSupersededFromTheWholeList(t *testing.T) {
	failed := Facts{ID: "todo_f", Title: "Book the shuttle", CreatedAt: hours(-30), UpdatedAt: hours(-3),
		StartFailedAt: at(hours(-3)), StartError: "Desk Mac is offline", PlanID: "plan_shared", Brief: &Brief{ID: "brief_retry"}}
	finished := Facts{ID: "todo_d", Title: "book the shuttle!", CreatedAt: hours(-30), UpdatedAt: hours(-2),
		DoneAt: at(hours(-2)), PlanID: failed.PlanID, Brief: &Brief{ID: "different_brief"}}
	if Superseded([]Facts{failed, finished})[failed.ID] {
		t.Fatal("an independent task in the same plan superseded this start")
	}
	finished.Brief = failed.Brief
	whole := Views([]Facts{failed, finished}, testNow)[0]
	if whole.Phase != assistantwire.TodoPhaseDone || whole.Line == nil || whole.Line.Key != "superseded" {
		t.Fatalf("the whole list: %+v", whole)
	}
	if v := Views([]Facts{failed}, testNow)[0]; v.Reason != assistantwire.TodoReasonFailedStart {
		t.Fatalf("the part alone: %+v", v)
	}
	sup := Superseded([]Facts{failed, finished})
	failed.Superseded = sup[failed.ID]
	if v := Views([]Facts{failed}, testNow)[0]; !sameView(v, whole) {
		t.Fatalf("the part with Superseded set: %+v, the whole list's %+v", v, whole)
	}
}

// A step that only waits or is To do does not lift a parent that needs the owner; the more urgent of the two wins.
func TestStepRollsUpOnlyWhenMoreUrgent(t *testing.T) {
	parent, step := askingStep(nil)
	step.Sessions[0].State = proto.StateWorking
	parent.StartError, parent.StartFailedAt = "Desk Mac is offline", at(hours(-1))
	f := relate([]Facts{parent, step})[0]
	if v := View(f, testNow); v.Reason != assistantwire.TodoReasonFailedStart || v.Line.Args["step"] != "" {
		t.Fatalf("a failed start with a working step: %+v", v)
	}
	parent.StartError, parent.StartFailedAt = "", nil
	f = relate([]Facts{parent, step})[0]
	if v := View(f, testNow); v.Reason != assistantwire.TodoReasonAgentRunning || v.Line.Args["step"] != "Pick the hotel" {
		t.Fatalf("an idle parent with a working step: %+v", v)
	}
}

// workingStep is a step whose run works now, created after askingStep's step.
func workingStep(parent Facts) Facts {
	return Facts{ID: "todo_w", Title: "Find a dinner place", CreatedAt: hours(-28), UpdatedAt: hours(-28), PartOf: parent.ID,
		Agents:   []Agent{{MachineID: "m1", SessionID: "s2", Title: "Dinner search"}},
		Sessions: []proto.Session{{MachineID: "m1", SessionID: "s2", State: proto.StateWorking, StateSince: hours(-2)}}}
}

// While one of its steps works, a parent is in progress even when another step asks the owner: the working step leads
// its row, which lists no asks, and the asking step is a row of its own under Needs you, so nothing waiting on the owner
// is hidden.
func TestAWorkingStepKeepsItsParentInProgress(t *testing.T) {
	parent, asking := askingStep(nil)
	list := []Facts{parent, asking, workingStep(parent)}
	views := Views(list, testNow)
	v := views[0]
	if v.Phase != assistantwire.TodoPhaseWorking || v.Section != assistantwire.TodoListSectionWorking ||
		v.Reason != assistantwire.TodoReasonAgentRunning || v.Line == nil || v.Line.Args["step"] != "Find a dinner place" ||
		len(v.Asks) != 0 || v.NextActor != assistantwire.TodoNextActorSystem || v.Steps == nil || v.Steps.Total != 2 {
		t.Fatalf("parent with a working and an asking step: %+v (line %+v)", v, v.Line)
	}
	if s := views[1]; s.Section != assistantwire.TodoListSectionNeedsYou || len(s.Asks) != 1 {
		t.Fatalf("the asking step: %+v", s)
	}
	c := Counts(list, views)
	if c.NeedsYou != 1 || c.Sections["needs_you"] != 1 || c.Sections["working"] != 1 || c.InProgress != 1 || c.Open != 2 {
		t.Fatalf("the asking step must count as a row of its own beside its parent at work: %+v", c)
	}

	// The parent's own Agent at work leads the same way.
	parent.Agents = []Agent{{MachineID: "m1", SessionID: "s0", Title: "Trip planner"}}
	parent.Sessions = []proto.Session{{MachineID: "m1", SessionID: "s0", State: proto.StateWorking, StateSince: hours(-3)}}
	list = []Facts{parent, asking}
	views = Views(list, testNow)
	if v := views[0]; v.Section != assistantwire.TodoListSectionWorking || v.Line.Args["step"] != "" || len(v.Asks) != 0 {
		t.Fatalf("a working parent with an asking step: %+v", v)
	}
	if c := Counts(list, views); c.NeedsYou != 1 || c.InProgress != 1 {
		t.Fatalf("a working parent and its asking step count %+v", c)
	}
}

// With nothing at work, a step that waits on the owner still leads its parent into Needs you, its ask on the parent's
// row; a parent whose own decision waits stays there whatever its steps do; a to-do without steps reads as before.
func TestStepsWithoutLiveWorkStillNeedTheOwner(t *testing.T) {
	parent, asking := askingStep(nil)
	done := workingStep(parent)
	done.DoneAt, done.Sessions = at(hours(-1)), nil
	list := []Facts{parent, asking, done}
	views := Views(list, testNow)
	if v := views[0]; v.Section != assistantwire.TodoListSectionNeedsYou || v.Line.Args["step"] != "Pick the hotel" ||
		len(v.Asks) != 1 || v.NextActor != assistantwire.TodoNextActorOwner || v.Steps.Done != 1 {
		t.Fatalf("parent with a finished and an asking step: %+v", v)
	}
	if c := Counts(list, views); c.NeedsYou != 1 || c.Open != 1 {
		t.Fatalf("the parent carries its asking step: %+v", c)
	}

	parent.Ask = &Ask{Outcome: outcomeDecide, Verdict: "Which city?", Question: "Which city?", AskedAt: hours(-4)}
	list = []Facts{parent, asking, workingStep(parent)}
	views = Views(list, testNow)
	if v := views[0]; v.Section != assistantwire.TodoListSectionNeedsYou || v.Reason != assistantwire.TodoReasonOwnerDecides ||
		len(v.Asks) != 2 || v.NextActor != assistantwire.TodoNextActorOwner {
		t.Fatalf("a parent whose own decision waits: %+v", v)
	}
	if c := Counts(list, views); c.NeedsYou != 1 || c.Open != 1 {
		t.Fatalf("a parent in Needs you carries its asking step: %+v", c)
	}

	alone := Facts{ID: "todo_x", Title: "Water the plants", CreatedAt: hours(-3), UpdatedAt: hours(-3)}
	if v := Views([]Facts{alone}, testNow)[0]; !sameView(v, View(alone, testNow)) || v.Steps != nil {
		t.Fatalf("a to-do without steps: %+v", v)
	}
}

// A hand-made parent reads as the owner's own to-do, yet once one of its steps works its Agents hold the move; a queue
// decision about the parent keeps it the owner's.
func TestAWorkingStepHoldsAHandMadeParentsMove(t *testing.T) {
	parent, _ := askingStep(nil)
	parent.Origin = ""
	list := []Facts{parent, workingStep(parent)}
	if v := Views(list, testNow)[0]; v.Section != assistantwire.TodoListSectionWorking || v.NextActor != assistantwire.TodoNextActorSystem {
		t.Fatalf("a hand-made parent with a working step: %+v", v)
	}
	parent.Decisions = 1
	list = []Facts{parent, workingStep(parent)}
	if v := Views(list, testNow)[0]; v.Section != assistantwire.TodoListSectionWorking || v.NextActor != assistantwire.TodoNextActorOwner {
		t.Fatalf("a parent with a pending queue decision: %+v", v)
	}
}

// Every run that asks is an ask, the oldest first; line 2 names the oldest, and the to-do's own decision follows.
func TestRunAsksOldestFirst(t *testing.T) {
	f := Facts{ID: "todo_a", CreatedAt: hours(-5), UpdatedAt: hours(-5), Origin: "conv_main",
		Agents: []Agent{{MachineID: "m1", SessionID: "new", Title: "Newer"}, {MachineID: "m1", SessionID: "old", Title: "Older"}},
		Sessions: []proto.Session{
			{MachineID: "m1", SessionID: "new", State: proto.StateNeedsYou, StateSince: hours(-1), Asks: "Which day?"},
			{MachineID: "m1", SessionID: "old", State: proto.StateNeedsYou, StateSince: hours(-3), AttentionReason: "Allow the edit?"},
		},
		Ask: &Ask{Outcome: outcomeDecide, Verdict: "Needs your decision", AskedAt: hours(-2), Question: "Which hotel?"}}
	v := View(f, testNow)
	var ids []string
	for _, a := range v.Asks {
		ids = append(ids, a.ID)
	}
	want := []string{"run:m1/old@" + hours(-3).Format(time.RFC3339Nano), "run:m1/new@" + hours(-1).Format(time.RFC3339Nano),
		"todo:decision@" + hours(-2).Format(time.RFC3339Nano)}
	if !slices.Equal(ids, want) || v.Line.Args["run"] != "Older" || v.Line.Args["text"] != "Allow the edit?" ||
		!v.Since.Equal(hours(-3)) {
		t.Fatalf("asks %v, line %+v, since %v", ids, v.Line, v.Since)
	}
}

func TestATemporaryTerminalNeedsAnInputCardToPauseItsTodo(t *testing.T) {
	t.Parallel()
	f := Facts{ID: "todo_terminal", CreatedAt: hours(-2), UpdatedAt: hours(-1),
		Agents: []Agent{{MachineID: "m1", SessionID: "s1"}},
		Sessions: []proto.Session{{MachineID: "m1", SessionID: "s1", Status: proto.StatusBlocked, State: proto.StateNeedsYou,
			Facets: &proto.SessionFacets{InteractiveTerminal: &proto.InteractiveTerminal{ID: "lease"}}}}}
	if v := View(f, testNow); v.Section != assistantwire.TodoListSectionWorking || len(v.Asks) != 0 {
		t.Fatalf("a running terminal put the to-do in owner attention: %+v", v)
	}
	f.Interactions = []proto.Interaction{{ID: "screen", MachineID: "m1", SessionID: "s1", Kind: proto.IxScreen,
		InteractiveTerminalID: "lease", Screen: "Continue? [y/N]"}}
	if v := View(f, testNow); v.Section != assistantwire.TodoListSectionNeedsYou || len(v.Asks) != 1 || v.Asks[0].Interaction != "screen" {
		t.Fatalf("the terminal prompt did not appear in owner attention: %+v", v)
	}
}

// A run's ask is what its pending card asks, by the card's id: the session's own card before the manager's about its
// turn, then the oldest, then the lesser id, whatever order the cards come in. It is safe only when a notification may
// answer the card too, one question with options and nothing else, and its asker did not say going ahead cannot be
// undone: a password, fields to fill in, an MCP server's form, a tool approval, a plan, a question to answer in words,
// several questions, a Just me turn's card (a health conversation's comes marked so), a dialog on the screen, a card
// that cannot be undone and a run whose card the hub does not hold are open, and open_only on the lock screen. The
// to-do's own decision is as risky as the list says, and open when the list says nothing it knows.
func TestRunAskKindAndRiskFromItsCard(t *testing.T) {
	asks := func(cards ...proto.Interaction) assistantwire.OwnerAsk {
		f := Facts{ID: "todo_c", CreatedAt: hours(-5), UpdatedAt: hours(-5), Origin: "conv_main",
			Agents:       []Agent{{MachineID: "m1", SessionID: "s1", Title: "Visa form"}},
			Sessions:     []proto.Session{{MachineID: "m1", SessionID: "s1", State: proto.StateNeedsYou, StateSince: hours(-1)}},
			Interactions: cards}
		v := View(f, testNow)
		if len(v.Asks) != 1 {
			t.Fatalf("asks %+v", v.Asks)
		}
		return v.Asks[0]
	}
	card := func(id, kind string, edit func(*proto.Interaction)) proto.Interaction {
		c := proto.Interaction{ID: id, MachineID: "m1", SessionID: "s1", Kind: kind, CreatedAt: hours(-1)}
		if edit != nil {
			edit(&c)
		}
		return c
	}
	one := func(kind string, edit func(*proto.Interaction)) []proto.Interaction {
		return []proto.Interaction{card("ix", kind, edit)}
	}
	choose := []proto.Question{{Question: "Which office?",
		Options: []proto.QuestionOption{{Label: "Tokyo"}, {Label: "Osaka"}}}}
	safe, open := assistantwire.OwnerAskRiskSafe, assistantwire.OwnerAskRiskOpen
	for _, tc := range []struct {
		name       string
		cards      []proto.Interaction
		kind, risk string
	}{
		{"a question with options", one(proto.IxQuestion, func(c *proto.Interaction) { c.Questions = choose }),
			assistantwire.OwnerAskKindQuestion, safe},
		{"one of its questions in words", one(proto.IxQuestion, func(c *proto.Interaction) {
			c.Questions = append(slices.Clone(choose), proto.Question{Question: "Anything else?"})
		}), assistantwire.OwnerAskKindQuestion, open},
		{"a tool approval", one(proto.IxPermission, nil), assistantwire.OwnerAskKindTool, open},
		{"an approval with fields", one(proto.IxPermission, func(c *proto.Interaction) {
			c.Fields = []proto.Field{{Key: "passport", Label: "Passport number"}}
		}), assistantwire.OwnerAskKindForm, open},
		{"an approval that needs a password", one(proto.IxPermission, func(c *proto.Interaction) {
			c.Fields = []proto.Field{{Key: "user", Label: "User"}, {Key: "password", Label: "Password", Secret: true}}
		}), assistantwire.OwnerAskKindSecret, open},
		{"a screen that asks for a password", one(proto.IxScreen, func(c *proto.Interaction) { c.Secret = true }),
			assistantwire.OwnerAskKindSecret, open},
		{"a dialog on the screen", one(proto.IxScreen, nil), assistantwire.OwnerAskKindQuestion, open},
		{"an MCP server's form", one(proto.IxElicitation, nil), assistantwire.OwnerAskKindForm, open},
		{"a plan", one(proto.IxPlan, nil), assistantwire.OwnerAskKindPlan, open},
		{"one to choose several of", one(proto.IxQuestion, func(c *proto.Interaction) {
			c.Questions = []proto.Question{{Question: "Which sights?", MultiSelect: true,
				Options: []proto.QuestionOption{{Label: "Kinkaku-ji"}, {Label: "Ginkaku-ji"}}}}
		}), assistantwire.OwnerAskKindQuestion, safe},
		{"several questions with options", one(proto.IxQuestion, func(c *proto.Interaction) {
			c.Questions = append(slices.Clone(choose), proto.Question{Question: "Which day?",
				Options: []proto.QuestionOption{{Label: "Friday"}, {Label: "Saturday"}}})
		}), assistantwire.OwnerAskKindQuestion, open},
		{"a Just me turn's question", one(proto.IxQuestion, func(c *proto.Interaction) {
			c.Questions, c.Private = choose, true
		}), assistantwire.OwnerAskKindQuestion, open},
		{"a question its asker says cannot be undone", one(proto.IxQuestion, func(c *proto.Interaction) {
			c.Questions, c.Reversible = choose, new(bool)
		}), assistantwire.OwnerAskKindQuestion, open},
		{"a question its asker says can be undone", one(proto.IxQuestion, func(c *proto.Interaction) {
			yes := true
			c.Questions, c.Reversible = choose, &yes
		}), assistantwire.OwnerAskKindQuestion, safe},
		{"the oldest of two cards", []proto.Interaction{
			card("newer", proto.IxPermission, func(c *proto.Interaction) { c.CreatedAt = hours(-1) }),
			card("ix", proto.IxQuestion, func(c *proto.Interaction) { c.Questions, c.CreatedAt = choose, hours(-2) }),
		}, assistantwire.OwnerAskKindQuestion, safe},
		{"the session's own card before the manager's older one about its turn", []proto.Interaction{
			card("work", proto.IxQuestion, func(c *proto.Interaction) {
				c.ToolName, c.Questions, c.CreatedAt = assistantwire.WorkCardTool, choose, hours(-2)
			}),
			card("ix", proto.IxPermission, nil),
		}, assistantwire.OwnerAskKindTool, open},
		{"two cards of one instant, the lesser id", []proto.Interaction{
			card("ix_z", proto.IxQuestion, func(c *proto.Interaction) { c.Questions = choose }),
			card("ix", proto.IxPermission, nil),
		}, assistantwire.OwnerAskKindTool, open},
	} {
		wantLock := assistantwire.OwnerAskLockscreenOpenOnly
		if tc.risk == safe {
			wantLock = assistantwire.OwnerAskLockscreenAnswer
		}
		backward := slices.Clone(tc.cards)
		slices.Reverse(backward)
		for _, cards := range [][]proto.Interaction{tc.cards, backward} {
			a := asks(cards...)
			if a.Kind != tc.kind || a.Risk != tc.risk || a.Lockscreen != wantLock || a.Interaction != "ix" {
				t.Errorf("%s: kind %s, risk %s, lockscreen %s, interaction %q; want %s, %s, %s, ix", tc.name, a.Kind,
					a.Risk, a.Lockscreen, a.Interaction, tc.kind, tc.risk, wantLock)
			}
		}
	}
	another := card("ix_other", proto.IxQuestion, func(c *proto.Interaction) { c.SessionID, c.Questions = "s2", choose })
	if a := asks(another); a.Kind != assistantwire.OwnerAskKindQuestion || a.Interaction != "" || a.Risk != open ||
		a.Lockscreen != assistantwire.OwnerAskLockscreenOpenOnly {
		t.Errorf("a run whose card the hub does not hold: %+v", a)
	}

	for listed, want := range map[string]string{safe: safe, open: open, "": open, "later": open} {
		f := Facts{ID: "todo_d", CreatedAt: hours(-5), UpdatedAt: hours(-5), Origin: "conv_main", Agents: []Agent{},
			Ask: &Ask{Outcome: outcomeDecide, Verdict: "Needs your decision", AskedAt: hours(-2), Question: "Which hotel?",
				Risk: listed}}
		if v := View(f, testNow); len(v.Asks) != 1 || v.Asks[0].Risk != want {
			t.Errorf("a decision listed %q: %+v", listed, v.Asks)
		}
	}
}

// A request holding on a step's delivery waits only when something is really there to wait on: not on a "stopped at a
// PR" with no PR (only a branch was pushed), nor on a PR closed unmerged. The step itself is closed, so Done.
func TestHoldingRequestWaitsOnlyOnSomethingReal(t *testing.T) {
	done := hours(-5)
	held := func(state, pr string) Facts {
		return Facts{ID: "todo_d", Title: "Ship it", PartOf: "todo_p", CreatedAt: hours(-30), UpdatedAt: done, DoneAt: &done,
			DoneBy: doneByReview, PRURL: pr, Delivery: &Delivery{State: state, At: done}}
	}
	parent := Facts{ID: "todo_p", Title: "The request", CreatedAt: hours(-40), UpdatedAt: hours(-2), Closeout: closeoutHolding}
	waiting := func(step Facts) bool {
		views := Views([]Facts{parent, step}, testNow)
		if views[1].Phase != assistantwire.TodoPhaseDone || views[1].Section == assistantwire.TodoListSectionWaiting {
			t.Fatalf("closed work is done, wherever its delivery stopped: %+v", views[1])
		}
		return views[0].Section == assistantwire.TodoListSectionWaiting && views[0].Reason == assistantwire.TodoReasonDelivering
	}
	const pr = "https://github.com/example/app/pull/9"
	if !waiting(held(deliveryPR, pr)) || !waiting(held(deliveryMerged, "")) {
		t.Fatal("a delivery stopped at a real PR, or merged, is awaited")
	}
	if waiting(held(deliveryPR, "")) {
		t.Fatal("no PR on record: stopped at nothing")
	}
	closed := held(deliveryPR, pr)
	closed.PRStatus = &PRStatus{URL: pr, State: prClosed}
	if waiting(closed) {
		t.Fatal("its PR was closed unmerged")
	}
	merged := held(deliveryPR, pr)
	merged.PRStatus = &PRStatus{URL: pr, State: "merged"}
	if !waiting(merged) {
		t.Fatal("its PR merged, not yet live: still awaited")
	}
}

func TestPersonalReminderEntersNeedsYouAtItsDeadline(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	row := Facts{ID: "todo_errand", CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Hour)}
	if v := View(row, now); v.Section != assistantwire.TodoListSectionTodo {
		t.Fatalf("memo without a reminder: %+v", v)
	}

	row.RemindAt = &now
	if v := View(row, now.Add(-time.Nanosecond)); v.Section != assistantwire.TodoListSectionTodo || !v.NextChangeAt.Equal(now) {
		t.Fatalf("future reminder: %+v", v)
	}
	if v := View(row, now); v.Section != assistantwire.TodoListSectionNeedsYou || !v.Since.Equal(now) || v.NextActor != assistantwire.TodoNextActorOwner {
		t.Fatalf("due reminder: %+v", v)
	}
	later := now.AddDate(0, 0, 1)
	row.RemindAt = &later
	if v := View(row, now); v.Section != assistantwire.TodoListSectionTodo || !v.NextChangeAt.Equal(later) {
		t.Fatalf("rescheduled reminder: %+v", v)
	}
	row.Origin = "assistant-example"
	if v := View(row, later); v.Section == assistantwire.TodoListSectionNeedsYou {
		t.Fatalf("dispatched task's reminder must not be an owner action: %+v", v)
	}
}
