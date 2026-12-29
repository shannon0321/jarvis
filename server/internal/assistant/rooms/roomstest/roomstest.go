// Package roomstest joins the shared chats of several installations in one test. Each side has its own manager database
// and domain, on one fake clock, and reaches another only through Dependencies.Call, with every message encoded and
// decoded as it crosses and recorded in Net.Wire. Nothing runs on its own: the test calls the routes, the assistant's
// methods, Exchange and Advance.
package roomstest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/a2aengine"
	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
	"github.com/shannon0321/jarvis/server/internal/extwire"
	"github.com/shannon0321/jarvis/server/internal/secretkey"
)

// Net is the installations and what crossed between them.
type Net struct {
	Clock *Clock
	// Wire is every message that crossed, requests and answers, as they were encoded; Messages picks a link's.
	Wire []string
	// Lose, when set, says which calls lose their request or their answer.
	Lose func() (request, answer bool)
	// Tamper, when set, may change a message before it arrives: a request on its way to a host, or the host's answer.
	Tamper func(answer bool, s *assistantwire.RoomSync)

	t     testing.TB
	mu    sync.Mutex
	sides map[string]*Side // by address
	order []*Side          // as they were added
	links []string         // the link of each message of Wire
}

// New makes a Net whose clock starts at a fixed time.
func New(t testing.TB) *Net {
	return &Net{t: t, Clock: NewClock(time.Date(2030, 5, 6, 9, 0, 0, 0, time.UTC)), sides: map[string]*Side{}}
}

// Side is one installation: a manager database and the rooms over it, behind a hub that knows its credentials.
type Side struct {
	Name    string
	Address string
	Domain  *rooms.Domain
	Store   roomstore.Store
	Profile assistantwire.RoomProfile
	// Told, Notified and Revoked are what the rooms asked of the rest of the manager.
	Told     []rooms.Turn
	Notified []assistantwire.RoomLine
	Revoked  []string
	// Changes counts Dependencies.Changed.
	Changes int
	// Configure changes the dependencies at every start.
	Configure func(*rooms.Dependencies)
	// Tell answers a turn; nil: a session per room is made and kept.
	Tell func(rooms.Turn) (string, error)
	// HubDown, when set, fails the ending of a credential with it.
	HubDown error
	// RevokeCalls counts the endings asked for, and RevokeWithin is how long the last one was given.
	RevokeCalls  int
	RevokeWithin time.Duration
	// Off makes the installation unreachable: it calls nobody, and nothing of its own becomes due.
	Off bool

	net         *Net
	db          *managerstore.Store
	sealer      *secretkey.Box
	mux         *http.ServeMux
	mu          sync.Mutex        // over what follows and Told, Notified, Revoked and Changes
	credentials map[string]string // the hub's, by room
}

// locked runs fn holding the side's records.
func (s *Side) locked(fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn()
}

// Side adds an installation whose owner is name, with an assistant of its own.
func (n *Net) Side(name, assistant string) *Side {
	n.t.Helper()
	d, err := managerstore.Open(context.Background(), dbtest.Path(n.t))
	if err != nil {
		n.t.Fatal(err)
	}
	n.t.Cleanup(d.Close)
	st, ok := roomstore.Of(d)
	if !ok {
		n.t.Fatal("db.DB is no database")
	}
	s := &Side{Name: name, Address: "https://" + strings.ToLower(name) + ".example.com", Store: st, net: n, db: d,
		sealer: secretkey.New(""), credentials: map[string]string{},
		Profile: assistantwire.RoomProfile{Name: name, Assistant: assistant, Hue: "teal"}}
	n.sides[s.Address] = s
	n.order = append(n.order, s)
	s.Start()
	return s
}

// Start makes the side's domain, dropping what the one before kept in memory: a restart of the manager.
func (s *Side) Start() {
	deps := rooms.Dependencies{
		Store:  func() rooms.Store { return s.Store },
		Me:     func(context.Context) (assistantwire.RoomProfile, error) { return s.Profile, nil },
		Call:   s.net.call,
		Sealer: s.sealer,
		Clock:  s.net.Clock,
		Spawn:  func(fn func()) { fn() },
		Guard: func(text string) string {
			return a2aengine.ScanParts([]a2awire.Part{{Text: &text}})
		},
		Tell: func(_ context.Context, turn rooms.Turn) (string, error) {
			s.locked(func() { s.Told = append(s.Told, turn) })
			if s.Tell != nil {
				return s.Tell(turn)
			}
			if turn.Session != "" {
				return turn.Session, nil
			}
			return "session-" + s.Name + "-" + turn.Room.ID, nil
		},
		Notify: func(_ context.Context, _ rooms.Room, l assistantwire.RoomLine) {
			s.locked(func() { s.Notified = append(s.Notified, l) })
		},
		Changed: func() { s.locked(func() { s.Changes++ }) },
		Revoke: func(ctx context.Context, room string) error {
			var down error
			s.locked(func() {
				s.RevokeCalls++
				if deadline, ok := ctx.Deadline(); ok {
					s.RevokeWithin = time.Until(deadline)
				}
				if down = s.HubDown; down == nil {
					s.Revoked = append(s.Revoked, room)
					delete(s.credentials, room)
				}
			})
			return down
		},
		DefaultPermissionMode: func(context.Context) (string, error) { return "default", nil },
		Where:                 func(context.Context, string) string { return "computer-" + s.Name },
		Manager:               assistantwire.AssistantID,
		Logf:                  func(format string, args ...any) { s.net.t.Logf(s.Name+": "+format, args...) },
	}
	if s.Configure != nil {
		s.Configure(&deps)
	}
	s.Domain = rooms.New(deps)
	s.mux = http.NewServeMux()
	s.Domain.Register(func(p string, fn http.HandlerFunc) { s.mux.HandleFunc(p, fn) }, func(fn http.HandlerFunc) http.HandlerFunc { return fn })
}

var errLost = errors.New("the network lost it")

// call is one call of a member to a host: the hub lets its credential through, and the two messages cross as JSON.
func (n *Net) call(ctx context.Context, link rooms.Link, in assistantwire.RoomSync) (assistantwire.RoomSync, error) {
	var none assistantwire.RoomSync
	raw, err := n.encode(false, in)
	if err != nil {
		return none, err
	}
	n.record(link.Room, strings.Join(link.Addresses, " ")+" "+link.Pin+" "+link.Room+" "+link.Credential+" "+link.Manager+" "+string(raw))
	var loseRequest, loseAnswer bool
	if n.Lose != nil {
		loseRequest, loseAnswer = n.Lose()
	}
	host := n.sides[link.Addresses[0]]
	if host == nil || host.Off || loseRequest {
		return none, rooms.Fail(assistantwire.CodeRoomUnreachable, errLost)
	}
	var credential string
	host.locked(func() { credential = host.credentials[link.Room] })
	if credential == "" || credential != link.Credential {
		return none, rooms.Fail(assistantwire.CodeRoomClosed, errors.New("the hub does not know the credential"))
	}
	status, body := host.serve(ctx, link.Room, raw)
	var out assistantwire.RoomSync
	if status == http.StatusOK {
		if err := json.Unmarshal(body, &out); err != nil {
			return none, err
		}
		if body, err = n.encode(true, out); err != nil {
			return none, err
		}
	}
	n.record(link.Room, string(body))
	if loseAnswer {
		return none, rooms.Fail(assistantwire.CodeRoomUnreachable, errLost)
	}
	if status != http.StatusOK {
		var refusal struct{ Code string }
		_ = json.Unmarshal(body, &refusal)
		return none, rooms.Fail(refusal.Code, fmt.Errorf("status %d: %s", status, body))
	}
	out = none
	return out, json.Unmarshal(body, &out)
}

// encode is a message as it crosses, after Tamper had it.
func (n *Net) encode(answer bool, s assistantwire.RoomSync) ([]byte, error) {
	raw, err := json.Marshal(s)
	if err != nil || n.Tamper == nil {
		return raw, err
	}
	var copied assistantwire.RoomSync
	if err := json.Unmarshal(raw, &copied); err != nil {
		return nil, err
	}
	n.Tamper(answer, &copied)
	return json.Marshal(copied)
}

// serve hands a call for room to the side's route, as its hub does once the credential holds.
func (s *Side) serve(ctx context.Context, room string, body []byte) (int, []byte) {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/a2a/rooms/"+room+"/sync", bytes.NewReader(body))
	req.Header.Set(assistantwire.ScopesHeader, extwire.A2ARoomPrefix+room)
	res := httptest.NewRecorder()
	s.mux.ServeHTTP(res, req.WithContext(ctx))
	return res.Code, res.Body.Bytes()
}

// Call sends a message of the test's own making to the side's sync route with the room's credential, and answers the
// status, the error code and the body.
func (s *Side) Call(room, body string) (int, string, []byte) {
	s.net.t.Helper()
	status, out := s.serve(context.Background(), room, []byte(body))
	var refusal struct{ Code string }
	if status != http.StatusOK {
		_ = json.Unmarshal(out, &refusal)
	}
	return status, refusal.Code, out
}

func (n *Net) record(link, message string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.Wire, n.links = append(n.Wire, message), append(n.links, link)
}

// Messages are the requests and answers that crossed on the link room.
func (n *Net) Messages(room string) (out []string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for i, link := range n.links {
		if link == room {
			out = append(out, n.Wire[i])
		}
	}
	return out
}

// Route calls one of the owner's routes and answers the status, the error code and the body.
func (s *Side) Route(method, path string, body any) (int, string, []byte) {
	s.net.t.Helper()
	var in io.Reader
	if body != nil {
		raw, ok := body.(string)
		if !ok {
			b, err := json.Marshal(body)
			if err != nil {
				s.net.t.Fatal(err)
			}
			raw = string(b)
		}
		in = strings.NewReader(raw)
	}
	res := httptest.NewRecorder()
	s.mux.ServeHTTP(res, httptest.NewRequest(method, path, in))
	var refusal struct{ Code string }
	if res.Code != http.StatusOK {
		_ = json.Unmarshal(res.Body.Bytes(), &refusal)
	}
	return res.Code, refusal.Code, res.Body.Bytes()
}

// ok is a Route that must succeed, its answer decoded into out when out is not nil.
func (s *Side) ok(out any, method, path string, body any) {
	s.net.t.Helper()
	status, code, raw := s.Route(method, path, body)
	if status != http.StatusOK {
		s.net.t.Fatalf("%s: %s %s: %d %s %s", s.Name, method, path, status, code, raw)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			s.net.t.Fatal(err)
		}
	}
}

var ids struct {
	sync.Mutex
	n int
}

// ID is a fresh id of prefix and 24 hex digits, as a page makes them.
func ID(prefix string) string {
	ids.Lock()
	defer ids.Unlock()
	ids.n++
	return fmt.Sprintf("%s%024x", prefix, ids.n)
}

// Invite makes a room on s with a credential at its hub, and the invitation to it.
func (s *Side) Invite() (room, invitation string) {
	s.net.t.Helper()
	room = ID("room_")
	credential := "credential-" + room
	s.locked(func() { s.credentials[room] = credential })
	var out assistantwire.RoomInvitationText
	s.ok(&out, http.MethodPost, "/api/v1/rooms", assistantwire.RoomCreate{ID: room, Credential: credential, Addresses: []string{s.Address}})
	return room, out.Invitation
}

// Join takes an invitation.
func (s *Side) Join(invitation string) string {
	s.net.t.Helper()
	var out assistantwire.RoomJoined
	s.ok(&out, http.MethodPost, "/api/v1/rooms/join", assistantwire.RoomInvitationText{Invitation: invitation})
	return out.ID
}

// Agree presses "Same words, connect".
func (s *Side) Agree(room string) {
	s.net.t.Helper()
	s.ok(nil, http.MethodPost, "/api/v1/rooms/"+room+"/agree", nil)
}

// Leave takes an invitation back, refuses the words or disconnects.
func (s *Side) Leave(room string) {
	s.net.t.Helper()
	s.ok(nil, http.MethodPost, "/api/v1/rooms/"+room+"/leave", nil)
}

// Say is the owner's line, and its id.
func (s *Side) Say(room, text string) string {
	s.net.t.Helper()
	line := ID("line_")
	s.ok(nil, http.MethodPost, "/api/v1/rooms/"+room+"/lines", assistantwire.RoomSay{ID: line, Text: text})
	return line
}

// Lines are the lines of the newest page.
func (s *Side) Lines(room string) []assistantwire.RoomLineView {
	s.net.t.Helper()
	return s.Page(room).Lines
}

// Row is a room's row; false when there is none.
func (s *Side) Row(room string) (assistantwire.RoomRow, bool) {
	s.net.t.Helper()
	rows, _, err := s.Domain.Rows(context.Background())
	if err != nil {
		s.net.t.Fatal(err)
	}
	for _, r := range rows {
		if r.ID == room {
			var out assistantwire.RoomRow
			if err := json.Unmarshal(r.Row, &out); err != nil {
				s.net.t.Fatal(err)
			}
			return out, true
		}
	}
	return assistantwire.RoomRow{}, false
}

// Exchange is one call of the member's link, without waiting.
func (s *Side) Exchange(room string) (done bool, err error) {
	return s.Domain.Exchange(context.Background(), room, 0)
}

// Advance moves the clock on and lets every side do what has become due.
func (n *Net) Advance(d time.Duration) {
	n.Clock.Advance(d)
	for _, s := range n.order {
		if !s.Off {
			s.Domain.Tick(context.Background())
		}
	}
}

// Sync makes the calls of every link, round after round, until nothing reads differently anywhere: what was said, asked
// and decided has crossed. Each round moves the clock a little, so that the budgets of the calls hold.
func (n *Net) Sync() {
	n.t.Helper()
	quiet := 0
	// Two quiet rounds: a host that learns what a member has in one sends the lines in the next.
	for round := 0; quiet < 2; round++ {
		if round == 100 {
			n.t.Fatal("the sides never settle")
		}
		before := n.changes()
		for _, s := range n.order {
			if s.Off {
				continue
			}
			for _, room := range s.joined() {
				_, _ = s.Exchange(room) // a call that is lost is made again next round
			}
		}
		n.Advance(100 * time.Millisecond)
		if n.changes() == before {
			quiet++
		} else {
			quiet = 0
		}
	}
}

func (n *Net) changes() (sum int) {
	for _, s := range n.order {
		s.locked(func() { sum += s.Changes })
	}
	return sum
}

// joined are the chats of two this side joined by an invitation: the links whose calls are its to make.
func (s *Side) joined() (out []string) {
	s.net.t.Helper()
	rooms, err := s.Store.Rooms(context.Background())
	if err != nil {
		s.net.t.Fatal(err)
	}
	for _, r := range rooms {
		if r.Name != "" {
			continue
		}
		for _, p := range r.People {
			var profile assistantwire.RoomProfile
			_ = json.Unmarshal(p.Profile, &profile)
			if profile.Name == s.Name && p.Side != r.Host {
				out = append(out, r.ID)
			}
		}
	}
	return out
}

// SideOf is other's side id, as s knows it from their chat of two.
func (s *Side) SideOf(other *Side) string {
	s.net.t.Helper()
	rows, _, err := s.Domain.Rows(context.Background())
	if err != nil {
		s.net.t.Fatal(err)
	}
	for _, r := range rows {
		var row assistantwire.RoomRow
		if err := json.Unmarshal(r.Row, &row); err != nil {
			s.net.t.Fatal(err)
		}
		if row.Name == "" && len(row.People) == 2 && row.People[1].Name == other.Name {
			return row.People[1].Side
		}
	}
	s.net.t.Fatalf("%s has no chat with %s", s.Name, other.Name)
	return ""
}

// Group starts a group of s, which hosts it, with members, and answers its id.
func (s *Side) Group(name string, members ...*Side) string {
	s.net.t.Helper()
	people := []string{}
	for _, m := range members {
		people = append(people, s.SideOf(m))
	}
	id := ID("room_")
	s.ok(nil, http.MethodPost, "/api/v1/rooms/groups", assistantwire.RoomGroupCreate{ID: id, Name: name, People: people})
	return id
}

// Page is the newest page of a room as its owner reads it.
func (s *Side) Page(room string) assistantwire.RoomLines {
	s.net.t.Helper()
	var out assistantwire.RoomLines
	s.ok(&out, http.MethodGet, "/api/v1/rooms/"+room+"/lines?limit=100", nil)
	return out
}

// Turns are the turns s was told for room.
func (s *Side) Turns(room string) (out []rooms.Turn) {
	s.locked(func() {
		for _, t := range s.Told {
			if t.Room.ID == room {
				out = append(out, t)
			}
		}
	})
	return out
}

// Connect opens a room between host and member: the invitation, the handshake, both owners agreeing, and the exchanges
// that bring each side up to date.
func (n *Net) Connect(host, member *Side) string {
	n.t.Helper()
	room, invitation := host.Invite()
	member.Join(invitation)
	host.Agree(room)
	member.Agree(room)
	for range 3 {
		if _, err := member.Exchange(room); err != nil {
			n.t.Fatal(err)
		}
	}
	return room
}

// Clock is a clock that moves only when told to.
type Clock struct {
	mu     sync.Mutex
	now    time.Time
	timers []timer
	armed  chan time.Duration
}

// Armed reports every wait that is set from now on, so that a test of what runs on its own knows when it waits.
func (c *Clock) Armed() <-chan time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.armed == nil {
		c.armed = make(chan time.Duration, 1000)
	}
	return c.armed
}

type timer struct {
	at time.Time
	ch chan time.Time
}

// NewClock is a Clock at now.
func NewClock(now time.Time) *Clock { return &Clock{now: now} }

// Now is the clock's time.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// After fires once the clock has moved d on.
func (c *Clock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := make(chan time.Time, 1)
	if d <= 0 {
		ch <- c.now
	} else {
		c.timers = append(c.timers, timer{c.now.Add(d), ch})
	}
	select {
	case c.armed <- d: // nil without Armed
	default:
	}
	return ch
}

// Advance moves the clock on by d and fires what became due.
func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	left := c.timers[:0]
	for _, t := range c.timers {
		if t.at.After(c.now) {
			left = append(left, t)
		} else {
			t.ch <- c.now
		}
	}
	c.timers = left
}
