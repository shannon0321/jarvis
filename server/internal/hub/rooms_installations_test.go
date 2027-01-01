package hub

// Installations of several people, each a hub with its manager, database and computer, joined only through the address
// each hub reports: its TLS port, which a colleague reaches from an address the hub does not trust. Every request that
// crosses and its answer are kept, and every test ends by looking for anything private in them.

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomstest"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/hubstore"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
	"github.com/shannon0321/jarvis/server/internal/egressguard"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// awayFrom is where a colleague's calls come from, to their host: an address on the internet (RFC 5737).
const awayFrom = "203.0.113.7:50123"

// atHome is where the owner's apps and their manager call from: the hub's own computer.
const atHome = "127.0.0.1:50123"

type installations struct {
	t        *testing.T
	clock    *roomstest.Clock // the shared chats' time, moved by the test
	patience time.Duration    // how long one wait may take
	step     time.Duration    // how far a wait moves the chats' time at once
	network  memoryNetwork
	wire     wireLog
	all      []*installation
}

type installation struct {
	net       *installations
	name      string
	assistant string
	hub       *Hub
	app       *httptest.Server // the owner's apps, through a tunnel on their own computer, and the manager's bus
	front     *httptest.Server // the hub's TLS port, which colleagues call
	owner     string           // the owner's credential
	secretKey string           // the manager's
	node      *assistantNode
	computer  *computer
	manager   *testAssistant
	db        *managerstore.Store      // the manager's
	private   map[string]string        // what must never cross from here: what it is → the words
	offline   atomic.Bool              // the TLS port refuses connections
	id        string                   // the assistant on the hub the owner's requests name, "" for the default
	links     map[*installation]string // the chat of two with each colleague
	older     sync.Map                 // rooms whose callers reach this hub as a version that knows no groups
	hubLog    *lockedBuffer            // what the hub logged
	tune      func(*assistant.Options) // what a test adds to the manager's options, from its next start
}

// lockedBuffer is a log that is written and read from several goroutines.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func newInstallations(t *testing.T) *installations {
	n := &installations{t: t, clock: roomstest.NewClock(time.Now()), patience: 20 * time.Second, step: 100 * time.Millisecond}
	// Added first, so they run after every server closed. Bubble time stands still once a test has returned, so what
	// ends by itself (the history's batched write) is given its time here.
	t.Cleanup(n.keptPrivate)
	t.Cleanup(func() { time.Sleep(time.Minute) })
	return n
}

// memoryNetwork is the test's network. synctest cannot tell when a real socket is quiet, so nothing here opens one: a
// loopback address leads to an in-memory server.
type memoryNetwork struct {
	mu    sync.Mutex
	ports map[string]func(context.Context) (net.Conn, error) // by address
}

// listen gives a server an address of its own, which dial connects to through connect.
func (w *memoryNetwork) listen(connect func(context.Context) (net.Conn, error)) (address string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ports == nil {
		w.ports = map[string]func(context.Context) (net.Conn, error){}
	}
	address = fmt.Sprintf("127.0.0.1:%d", 40000+len(w.ports))
	w.ports[address] = connect
	return address
}

func (w *memoryNetwork) dial(ctx context.Context, _, address string) (net.Conn, error) {
	w.mu.Lock()
	connect := w.ports[address]
	w.mu.Unlock()
	if connect == nil {
		return nil, fmt.Errorf("nothing listens at %s", address)
	}
	return connect(ctx)
}

// keptPrivate fails the test when anything private of an installation crossed.
func (n *installations) keptPrivate() {
	crossed := n.wire.text()
	for _, i := range n.all {
		for _, found := range leaked(crossed, i.private) {
			n.t.Errorf("%s's %s", i.name, found)
		}
	}
}

// leaked is which of private, each named by what it is, the text holds. A word that is empty finds nothing, and says so.
func leaked(text string, private map[string]string) (found []string) {
	for what, words := range private {
		if words == "" {
			found = append(found, what+": no word to look for")
		} else if strings.Contains(text, words) {
			found = append(found, fmt.Sprintf("%s crossed: %q", what, words))
		}
	}
	return found
}

// add is one installation: name is its owner's, assistantName its assistant's.
func (n *installations) add(name, assistantName string) *installation {
	t := n.t
	t.Helper()
	ctx := context.Background()
	lower := strings.ToLower(name)
	i := &installation{net: n, name: name, assistant: assistantName, owner: rand.Text(), secretKey: t.TempDir() + "/secret.key",
		links: map[*installation]string{}, hubLog: &lockedBuffer{}}
	h := newTestHub(t)
	h.logger.SetOutput(i.hubLog)
	st, err := hubstore.Open(ctx, dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	h.store, h.public.id, i.hub = st, "hub-"+lower, h
	useManagerDB(t, h, dbtest.Path(t))
	i.db = managerDB(t, h)
	node := newNamedAssistantNode(t, h, "vault-"+lower, name+"-private-desk")
	node.m.info.Home = "/home/me/private-" + lower
	i.node, i.computer = node, &computer{name: lower}
	node.answer = i.computer.answer
	session := "main-private-" + lower
	if err := managerDB(t, h).PutSetting(ctx, "assistant", assistant.Settings{MachineID: node.m.cfg.ID, Main: session, Timezone: "UTC"}); err != nil {
		t.Fatal(err)
	}
	i.computer.sessions = []proto.Session{{SessionID: session, Assistant: true, SourceInstanceID: "instance", Cwd: convDir, Status: proto.StatusIdle, UpdatedAt: time.Now()}}
	editSessions(node.m, func([]proto.Session) []proto.Session { return slices.Clone(i.computer.sessions) })
	node.known[session] = true
	if err := st.CreateDeviceToken(ctx, hubstore.DeviceToken{ID: "web-" + lower, Role: roleFull, Kind: "web", Name: "Web"}, hashToken(i.owner)); err != nil {
		t.Fatal(err)
	}

	// The hub's own TLS certificate and what it says of where it is reached, at a name of its own.
	h.cfg.Public.TLSListen = "127.0.0.1:0"
	h.public.addresses = func() ([]localAddress, error) { return nil, nil }
	if err := h.refreshTLS(time.Now()); err != nil {
		t.Fatal(err)
	}
	handler := idleBodies(h.routes())
	i.app = httptest.NewTestServer(t, from(atHome, handler))
	plain := i.app.Client().Transport.(*http.Transport).DialContext // starts the server, which sets URL
	address := n.network.listen(func(ctx context.Context) (net.Conn, error) { return plain(ctx, "tcp", "") })
	i.app.URL = "http://" + address
	i.front = httptest.NewTestServer(t, n.wire.record(name, i.asOlder(from(awayFrom, handler))))
	i.front.TLS = &tls.Config{Certificates: []tls.Certificate{*h.public.certificate}}
	i.front.Config.ErrorLog = log.New(io.Discard, "", 0)
	secure := i.front.Client().Transport.(*http.Transport).DialTLSContext
	address = n.network.listen(func(ctx context.Context) (net.Conn, error) {
		if i.offline.Load() { // as a network that lost the computer would
			return nil, errors.New("the computer is off")
		}
		c, err := secure(ctx, "tcp", "")
		if err != nil {
			return nil, err
		}
		return c.(*tls.Conn).NetConn(), nil // the caller does its own TLS, with the hub's certificate
	})
	i.front.URL = "https://" + address
	_, text, _ := net.SplitHostPort(address)
	port, _ := strconv.Atoi(text)
	h.cfg.Public.Advertise = []string{"https://" + lower + ".example.test:" + text}
	h.public.port = port
	if err := h.refreshEndpoints(time.Now()); err != nil {
		t.Fatal(err)
	}

	i.private = map[string]string{"computer": node.m.cfg.ID, "computer's name": node.m.cfg.Name, "home": node.m.info.Home,
		"main conversation": session, "owner's credential": i.owner, "hub's folder": h.cfg.dir}
	i.start()
	i.ok(nil, http.MethodPatch, "/api/v1/managers/"+assistantwire.AssistantID, map[string]any{"name": assistantName})
	i.ok(nil, http.MethodPut, "/api/v1/assistant/owner", map[string]any{"name": name})
	n.until(name+"'s manager knows both names", func() bool {
		var view struct {
			AssistantName string               `json:"assistant_name"`
			Owner         *assistantwire.Owner `json:"owner"`
		}
		i.ok(&view, http.MethodGet, "/api/v1/assistant", nil)
		return view.AssistantName == assistantName && view.Owner != nil && view.Owner.Name == name
	})
	n.all = append(n.all, i)
	return i
}

// from is next as a caller at address reaches it: the in-memory network's own addresses say nothing of who calls.
func from(address string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.Clone(r.Context())
		r.RemoteAddr = address
		next.ServeHTTP(w, r)
	})
}

// asOlder is next as a version that knows no groups calls it: without that word in the calls on the rooms in i.older.
func (i *installation) asOlder(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		room, sync := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/a2a/rooms/"), "/sync")
		if _, older := i.older.Load(room); sync && older {
			var body map[string]any
			raw, err := io.ReadAll(r.Body)
			if err == nil && json.Unmarshal(raw, &body) == nil {
				delete(body, "groups")
				raw, _ = json.Marshal(body)
			}
			r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(raw)), int64(len(raw))
		}
		next.ServeHTTP(w, r)
	})
}

// reach lets the calls reach the test's hubs under their names; the guard is the manager's otherwise.
func (n *installations) reach(o egressguard.Options) egressguard.Options {
	o.Dial = n.network.dial
	o.Policy = egressguard.AllowLoopback
	o.Lookup = func(_ context.Context, host string) ([]net.IP, error) {
		if strings.HasSuffix(host, ".example.test") {
			return []net.IP{net.IPv4(127, 0, 0, 1)}, nil
		}
		return nil, fmt.Errorf("no host %s in this test", host)
	}
	return o
}

// start runs the installation's manager, as the hub's own process does, on its database.
func (i *installation) start() {
	testServiceOptions.Store(i.hub, func(o *assistant.Options) {
		o.RoomClock, o.RoomEgress, o.SecretKey = i.net.clock, i.net.reach, i.secretKey
		if i.tune != nil {
			i.tune(o)
		}
	})
	i.manager = dialAssistant(i.net.t, i.hub, i.app.URL, true, func(o *assistant.BusOptions) { o.HTTPClient = i.app.Client() })
	i.private["manager's credential "+i.manager.token] = i.manager.token
}

// stop ends the installation's manager.
func (i *installation) stop() {
	i.net.t.Helper()
	i.manager.stop()
	<-i.manager.done
	st := &i.hub.assistant
	st.mu.Lock()
	st.got = false
	st.mu.Unlock()
	eventually(i.net.t, 5*time.Second, i.name+"'s manager gone", func() bool { return i.hub.busConnOf(assistantwire.AssistantID) == nil })
}

// off takes the installation off the network and stops its manager; on undoes it.
func (i *installation) off() {
	i.net.t.Helper()
	i.offline.Store(true)
	i.front.CloseClientConnections()
	i.stop()
}

func (i *installation) on() {
	i.net.t.Helper()
	i.offline.Store(false)
	i.start()
}

// ask makes one of the owner's requests on their own hub.
func (i *installation) ask(method, path string, body any) (status int, code string, answer []byte) {
	t := i.net.t
	t.Helper()
	var in io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		in = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, i.app.URL+path, in)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+i.owner)
	req.Header.Set("Content-Type", "application/json")
	if i.id != "" {
		req.Header.Set(ManagerHeader, i.id)
	}
	res, err := i.app.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	answer, err = io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	var said struct{ Code string }
	if res.StatusCode >= 300 {
		_ = json.Unmarshal(answer, &said)
	}
	return res.StatusCode, said.Code, answer
}

// ok is an ask that must succeed, its answer decoded into out when out is not nil.
func (i *installation) ok(out any, method, path string, body any) {
	i.net.t.Helper()
	status, code, answer := i.ask(method, path, body)
	if status != http.StatusOK {
		i.net.t.Fatalf("%s: %s %s: %d %s %s", i.name, method, path, status, code, answer)
	}
	if out != nil {
		if err := json.Unmarshal(answer, out); err != nil {
			i.net.t.Fatalf("%s: %s %s: %v", i.name, method, path, err)
		}
	}
}

// rows are the shared chats' rows on the owner's pages, as the app reads them.
func (i *installation) rows() []assistantwire.RoomRow {
	i.net.t.Helper()
	var page proto.RowsPage
	i.ok(&page, http.MethodGet, "/api/v1/rows?set="+proto.RowsRoom+"/"+cmp.Or(i.id, assistantwire.AssistantID), nil)
	var out []assistantwire.RoomRow
	for _, set := range page.Sets {
		for _, r := range set.Rows {
			var row assistantwire.RoomRow
			if err := json.Unmarshal(r.Row, &row); err != nil {
				i.net.t.Fatal(err)
			}
			out = append(out, row)
		}
	}
	return out
}

// row is one chat's row; false when there is none.
func (i *installation) row(room string) (assistantwire.RoomRow, bool) {
	i.net.t.Helper()
	for _, row := range i.rows() {
		if row.ID == room {
			return row, true
		}
	}
	return assistantwire.RoomRow{}, false
}

// page is the newest page of a chat as its owner reads it.
func (i *installation) page(room string) assistantwire.RoomLines {
	i.net.t.Helper()
	var out assistantwire.RoomLines
	i.ok(&out, http.MethodGet, "/api/v1/rooms/"+room+"/lines?limit=100", nil)
	return out
}

// lines are the lines of a chat as its owner reads them.
func (i *installation) lines(room string) []assistantwire.RoomLineView {
	i.net.t.Helper()
	return i.page(room).Lines
}

// said are the words of a chat's said lines, numbered ones only, each with the number.
func (i *installation) said(room string) []string {
	i.net.t.Helper()
	var out []string
	for _, l := range i.lines(room) {
		var body assistantwire.RoomSaidBody
		if l.Kind != assistantwire.RoomKindSaid || l.Seq == 0 || json.Unmarshal(l.Body, &body) != nil {
			continue
		}
		out = append(out, fmt.Sprint(l.Seq, " ", body.Text))
	}
	return out
}

// say is the owner's line in a chat.
func (i *installation) say(room, text string) {
	i.net.t.Helper()
	i.ok(nil, http.MethodPost, "/api/v1/rooms/"+room+"/lines", assistantwire.RoomSay{ID: newRoomID("line_"), Text: text})
}

func newRoomID(prefix string) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// until moves the shared chats' time on, a step at a time, until ok. It looks only once nothing in the test's bubble
// can run, and its limit is the bubble's time, so a slow machine takes longer and fails nothing.
func (n *installations) until(what string, ok func() bool) {
	n.t.Helper()
	deadline := time.Now().Add(n.patience)
	for synctest.Wait(); !ok(); synctest.Wait() {
		if time.Now().After(deadline) {
			n.t.Fatalf("not in time: %s", what)
		}
		n.clock.Advance(n.step)
		time.Sleep(n.step) // the manager's own timers keep pace with the chats'
	}
}

// invite is what the host's page does for an invitation: it mints the chat's credential at its hub, reads where the
// hub is reached and hands both to the manager, its own address first.
func (i *installation) invite(room string) (invitation, credential string) {
	i.net.t.Helper()
	var minted struct{ Token string }
	i.ok(&minted, http.MethodPost, "/api/v1/auth/tokens", map[string]any{"name": "Shared chat", "kind": "other", "scopes": []string{"a2a.room:" + room}})
	var reached struct {
		FP        string     `json:"fp"`
		Endpoints []Endpoint `json:"endpoints"`
	}
	i.ok(&reached, http.MethodGet, "/api/v1/endpoints", nil)
	addresses := []string{i.app.URL} // the page is open through a tunnel
	for _, e := range reached.Endpoints {
		addresses = append(addresses, e.URL)
	}
	var made assistantwire.RoomInvitationText
	i.ok(&made, http.MethodPost, "/api/v1/rooms", assistantwire.RoomCreate{ID: room, Credential: minted.Token, Addresses: addresses, Pin: reached.FP})
	i.private["room "+room+"'s credential in a body"] = `"` + minted.Token + `"`
	return made.Invitation, minted.Token
}

// compare waits until both owners see the same four words.
func (n *installations) compare(room string, host, member *installation) {
	n.t.Helper()
	n.until("the same words on both sides", func() bool {
		a, ok := host.row(room)
		b, also := member.row(room)
		return ok && also && a.State == assistantwire.RoomStateComparing && b.State == assistantwire.RoomStateComparing &&
			len(a.Words) == 4 && slices.Equal(a.Words, b.Words)
	})
}

// connect opens a chat between host and member.
func (n *installations) connect(host, member *installation) (room string) {
	n.t.Helper()
	room, _ = n.connectKeyed(host, member)
	return room
}

// connectKeyed is connect that answers the chat's credential too.
func (n *installations) connectKeyed(host, member *installation) (room, credential string) {
	n.t.Helper()
	room = newRoomID("room_")
	return room, n.connectAs(host, member, room)
}

// connectAs opens the chat room between host and member, and answers its credential.
func (n *installations) connectAs(host, member *installation, room string) (credential string) {
	n.t.Helper()
	invitation, credential := host.invite(room)
	var joined assistantwire.RoomJoined
	member.ok(&joined, http.MethodPost, "/api/v1/rooms/join", assistantwire.RoomInvitationText{Invitation: "Kira said: " + invitation})
	if joined.ID != room {
		n.t.Fatalf("joined %q", joined.ID)
	}
	n.compare(room, host, member)
	host.ok(nil, http.MethodPost, "/api/v1/rooms/"+room+"/agree", nil)
	member.ok(nil, http.MethodPost, "/api/v1/rooms/"+room+"/agree", nil)
	n.until("the chat is open on both sides", func() bool {
		a, _ := host.row(room)
		b, _ := member.row(room)
		return a.State == assistantwire.RoomStateOpen && b.State == assistantwire.RoomStateOpen
	})
	host.links[member], member.links[host] = room, room
	return credential
}

// another is a second assistant of i's owner on the same hub, with a database of its own.
func (i *installation) another(id, assistantName string) *installation {
	t := i.net.t
	t.Helper()
	store, err := managerstore.Open(context.Background(), dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	token, err := i.hub.createBusToken(context.Background(), id, assistantName)
	if err != nil {
		t.Fatal(err)
	}
	testServiceOptions.Store(i.hub, func(o *assistant.Options) {
		o.ID, o.RoomClock, o.RoomEgress, o.SecretKey = id, i.net.clock, i.net.reach, t.TempDir()+"/secret.key"
	})
	second := &installation{net: i.net, name: i.name, assistant: assistantName, hub: i.hub, app: i.app, front: i.front, owner: i.owner,
		node: i.node, computer: i.computer, private: i.private, id: id, db: store, links: map[*installation]string{}, hubLog: i.hubLog}
	second.manager = dialAssistantWithStores(t, i.hub, i.app.URL, true, store, nil, func(o *assistant.BusOptions) {
		o.ID, o.Token, o.HTTPClient = id, token, i.app.Client()
	})
	i.stop() // dialing took the default assistant's bus token: that one dials again, and keeps the computer
	i.start()
	second.ok(nil, http.MethodPut, "/api/v1/assistant/owner", map[string]any{"name": i.name})
	i.net.until(assistantName+" knows its names", func() bool {
		var view struct {
			AssistantName string `json:"assistant_name"`
		}
		second.ok(&view, http.MethodGet, "/api/v1/assistant", nil)
		return view.AssistantName == assistantName
	})
	return second
}

func TestTwoInstallationsConnectAndTalk(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		n := newInstallations(t)
		alice, bob := n.add("Alice", "Friday"), n.add("Bob", "Kira")
		room := n.connect(alice, bob)
		for _, side := range []*installation{alice, bob} {
			row, _ := side.row(room)
			if len(row.People) != 2 || row.People[0].Name != side.name || row.People[0].Assistant != side.assistant {
				t.Fatalf("%s sees %+v", side.name, row.People)
			}
		}

		session := n.chat(alice, room)
		alice.ok(nil, http.MethodPatch, "/api/v1/rooms/"+room, map[string]string{"permission_mode": proto.ModeBypass})
		alice.computer.mu.Lock()
		applied := slices.ContainsFunc(alice.computer.sessions, func(s proto.Session) bool {
			return s.SessionID == session && s.PermissionMode == proto.ModeBypass
		})
		alice.computer.mu.Unlock()
		if !applied {
			t.Fatal("the room change did not reach Alice's active assistant")
		}
		n.until("only Alice sees her permission mode", func() bool {
			mine, _ := alice.row(room)
			return mine.PermissionMode == proto.ModeBypass && mine.DefaultPermissionMode == proto.ModeDefault
		})
		alice.say(room, "Could you check the rollout order?")
		n.until("Bob has Alice's line", func() bool { return len(bob.said(room)) == 1 })
		bob.say(room, "Yes, after lunch.")
		n.bothHave(room, alice, bob, "2 Could you check the rollout order?", "3 Yes, after lunch.") // line 1 says they connected
		// What crossed is what the test looks at: the lines went to the host from away, and came back.
		crossed := n.wire.text()
		if other, _ := bob.row(room); other.PermissionMode != "" || strings.Contains(crossed, "permission_mode") || strings.Contains(crossed, proto.ModeBypass) {
			t.Fatal("a local permission choice crossed to the colleague")
		}
		for _, words := range []string{"Could you check the rollout order?", "Yes, after lunch.", `"name":"Alice"`, `"assistant":"Kira"`, "Authorization: Bearer "} {
			if !strings.Contains(crossed, words) {
				t.Errorf("%q is not in what crossed", words)
			}
		}
	})
}

// wireLog keeps every request that crossed between the installations and its answer, headers included, as text: a
// compressed answer unpacked.
type wireLog struct {
	mu        sync.Mutex
	exchanges []*exchange
}

// exchange is one request that reached the hub of an installation, and its answer once it has one.
type exchange struct {
	at, path, request, answer string
	status                    int
}

// count is how many answers of status crossed.
func (l *wireLog) count(status int) (n int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, x := range l.exchanges {
		if x.status == status {
			n++
		}
	}
	return n
}

// text is everything that crossed.
func (l *wireLog) text() string { return l.textOf(func(*exchange) bool { return true }) }

// link is everything that crossed on the calls of one chat of two.
func (l *wireLog) link(room string) string {
	return l.textOf(func(x *exchange) bool { return x.path == "/api/v1/a2a/rooms/"+room+"/sync" })
}

func (l *wireLog) textOf(pick func(*exchange) bool) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var b strings.Builder
	for _, x := range l.exchanges {
		if pick(x) {
			b.WriteString(x.request)
			b.WriteString(x.answer)
		}
	}
	return b.String()
}

// mark is how many exchanges there are, for answersSince.
func (l *wireLog) mark() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.exchanges)
}

// answersSince is how many answers on the calls of one chat of two, among the exchanges after mark, hold words.
func (l *wireLog) answersSince(mark int, room, words string) (n int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, x := range l.exchanges[mark:] {
		if x.path == "/api/v1/a2a/rooms/"+room+"/sync" && strings.Contains(x.answer, words) {
			n++
		}
	}
	return n
}

// largest is the bytes of the largest request and of the largest answer that crossed, headers included.
func (l *wireLog) largest() (request, answer int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, x := range l.exchanges {
		request, answer = max(request, len(x.request)), max(answer, len(x.answer))
	}
	return request, answer
}

func asText(head string, headers http.Header, body []byte) string {
	var b bytes.Buffer
	b.WriteString(head + "\n")
	_ = headers.Write(&b)
	b.Write(body)
	b.WriteString("\n")
	return b.String()
}

func (l *wireLog) record(at string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			body = append(body, "unread: "+err.Error()...)
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		x := &exchange{at: at, path: r.URL.Path, request: asText(r.Method+" "+r.URL.String()+" Host: "+r.Host, r.Header, body)}
		l.mu.Lock()
		l.exchanges = append(l.exchanges, x)
		l.mu.Unlock()
		rec := &recorded{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		answer := rec.body.Bytes()
		if w.Header().Get("Content-Encoding") == "gzip" {
			if z, err := gzip.NewReader(bytes.NewReader(answer)); err == nil {
				answer, _ = io.ReadAll(z)
			}
		}
		text := asText(fmt.Sprint("answer ", rec.status), w.Header(), answer)
		l.mu.Lock()
		x.answer, x.status = text, rec.status
		l.mu.Unlock()
	})
}

type recorded struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (r *recorded) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func (r *recorded) Write(p []byte) (int, error) {
	r.body.Write(p)
	return r.ResponseWriter.Write(p)
}

func (r *recorded) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func TestRoomSendWaitsForAnActualAnswer(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		n := newInstallations(t)
		alice, bob := n.add("Alice", "Friday"), n.add("Bob", "Kira")
		room := n.connect(alice, bob)
		friday, kira := n.chat(alice, room), n.chat(bob, room)
		const call, reply = "@Kira when is the meeting?", "At noon."
		alice.turn(friday, func() { alice.must(friday, "room_send", map[string]any{"text": call}) })
		n.readsIn(bob, kira, call)
		n.clock.Advance(10 * time.Minute)
		bob.reply(kira, reply)
		turnEnded(t, bob.hub, bob.node.m.cfg.ID, kira)

		var next message
		n.until("Friday receives the first turn after the call", func() bool {
			var ok bool
			next, ok = alice.computer.take(func(m message) bool { return m.session == friday })
			return ok
		})
		if !strings.Contains(next.text, reply) || alice.woken() != 1 || len(alice.lines(room)) != 3 {
			t.Fatalf("turns %d, lines %d, first turn %q", alice.woken(), len(alice.lines(room)), next.text)
		}
	})
}

// Replay the shape of a busy room from the host's log through both managers,
// the node inputs, the colleague link and both owners' pages.
func TestRoomCallsAcrossInstallations(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		n := newInstallations(t)
		alice, bob := n.add("Alice", "Friday"), n.add("Bob", "Kira")
		room := n.connect(alice, bob)
		n.chat(alice, room)
		kira := n.chat(bob, room)
		local, _ := alice.row(room)
		st, _ := roomstore.Of(alice.db)
		var first string
		for i := range 51 {
			l := roomstore.Line{ID: newRoomID("line_"), Room: room, Side: local.Me, Assistant: i >= 12, At: n.clock.Now(), Kind: assistantwire.RoomKindSaid}
			if i == 0 {
				first = l.ID
			}
			if i >= 22 {
				l.Kind = assistantwire.RoomKindTask
				l.Body, _ = json.Marshal(assistantwire.RoomTaskBody{Card: "card_000000000000000000000001", Title: "Review the checklist", State: assistantwire.RoomCardWorking})
			} else {
				l.Body, _ = json.Marshal(assistantwire.RoomSaidBody{Text: fmt.Sprintf("Kira and Friday, item %d", i)})
			}
			if _, _, err := st.Write(t.Context(), l, true); err != nil {
				t.Fatal(err)
			}
		}
		alice.say(room, "Thanks, Kira.")
		n.until("both pages have all 52 lines after connection", func() bool { return len(bob.lines(room)) == 53 && len(alice.lines(room)) == 53 })
		if alice.woken()+bob.woken() != 0 {
			t.Fatal("plain conversation started an assistant")
		}
		alice.ok(nil, http.MethodPost, "/api/v1/rooms/"+room+"/lines", assistantwire.RoomSay{
			ID: newRoomID("line_"), Text: "@Bob @Kira what time is it?", ReplyTo: first})
		m := n.readsIn(bob, kira, "@Kira what time is it?")
		if !strings.Contains(m.text, "Quoted message for context only") || !strings.Contains(m.text, "Alice:\n> Kira and Friday, item 0") || strings.Count(m.text, "item 0") != 1 {
			t.Fatalf("quoted call: %s", m.text)
		}
		call, _, ok := bob.line(room, "@Kira what time is it?")
		if !ok || call.ReplyTo != first || !slices.Equal(call.HumanMentions, []string{local.People[1].Side}) {
			t.Fatalf("member page: %+v", call)
		}
		bob.turn(kira, func() { bob.reply(kira, "At noon.") })
		n.until("one attributed answer on the host", func() bool {
			call, _, ok := alice.line(room, "@Kira what time is it?")
			_, answer, posted := alice.line(room, "At noon.")
			return ok && posted && answer.Answers == call.ID
		})
		bob.stop()
		bob.start()
		n.until("the restarted member has the answer", func() bool { _, _, ok := bob.line(room, "At noon."); return ok })
		if alice.woken() != 0 || bob.woken() != 1 || len(alice.lines(room)) != 55 || len(bob.lines(room)) != 55 {
			t.Fatalf("starts %d/%d, lines %d/%d", alice.woken(), bob.woken(), len(alice.lines(room)), len(bob.lines(room)))
		}

		// A human can follow up on the assistant's answer without retyping its address.
		answer, _, _ := alice.line(room, "At noon.")
		follow := assistantwire.RoomSay{ID: newRoomID("line_"), Text: "Which time zone?", ReplyTo: answer.ID}
		alice.ok(nil, http.MethodPost, "/api/v1/rooms/"+room+"/lines", follow)
		m = n.readsIn(bob, kira, follow.Text)
		if !strings.Contains(m.text, "Quoted message for context only") || !strings.Contains(m.text, "> At noon.") ||
			!strings.Contains(m.text, "Only this call is a request.") {
			t.Fatalf("follow-up: %s", m.text)
		}
		bob.turn(kira, func() { bob.reply(kira, "UTC.") })
		n.until("the new answer refers to the follow-up", func() bool {
			_, body, ok := alice.line(room, "UTC.")
			return ok && body.Answers == follow.ID
		})
		if alice.woken() != 0 || bob.woken() != 2 {
			t.Fatalf("follow-up starts %d/%d", alice.woken(), bob.woken())
		}
	})
}

func TestRoomAttachmentsThroughAuthenticatedHubs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newInstallations(t)
		alice, bob := n.add("Alice", "Friday"), n.add("Bob", "Kira")
		room, token := n.connectKeyed(alice, bob)
		path := "/api/v1/rooms/" + room
		id := newRoomID("line_")
		data := bytes.Repeat([]byte{0, 1, 2, 3}, 200000)
		var posted assistantwire.RoomLineView
		png := hubTodoPNG(t)
		alice.ok(&posted, "POST", path+"/attachments", map[string]any{"id": id, "text": "review", "attachments": []any{
			map[string]any{"name": "report.bin", "data": data}, map[string]any{"name": "photo.png", "data": png}}})
		get := path + "/lines/" + id + "/attachments/0?inline=1"
		for _, tok := range []string{"", token} {
			for method, url := range map[string]string{"POST": path + "/attachments", "GET": get} {
				req, _ := http.NewRequest(method, alice.app.URL+url, nil)
				if tok != "" {
					req.Header.Set("Authorization", "Bearer "+tok)
				}
				res, err := alice.app.Client().Do(req)
				if err != nil {
					t.Fatal(err)
				}
				res.Body.Close()
				if res.StatusCode != 401 && res.StatusCode != 403 {
					t.Fatalf("untrusted %s: %d", method, res.StatusCode)
				}
			}
		}
		n.until("attached line", func() bool { return len(bob.lines(room)) == 2 })
		req, _ := http.NewRequest("GET", bob.app.URL+get, nil)
		req.Header.Set("Authorization", "Bearer "+bob.owner)
		res, err := bob.app.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		got, err := io.ReadAll(res.Body)
		if err != nil || !bytes.Equal(got, data) || res.Header.Get("Content-Disposition") != "attachment; filename=report.bin" || res.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("download %d: %v, %d bytes, %v", res.StatusCode, res.Header, len(got), err)
		}
		req.URL.Path = path + "/lines/" + id + "/attachments/1"
		preview, err := bob.app.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer preview.Body.Close()
		pic, err := io.ReadAll(preview.Body)
		if err != nil || base64.StdEncoding.EncodeToString(pic) != png || preview.Header.Get("Content-Type") != "image/png" || preview.Header.Get("Content-Disposition") != "inline; filename=photo.png" {
			t.Fatalf("image preview %d: %v, %d bytes, %v", preview.StatusCode, preview.Header, len(pic), err)
		}
	})
}

func TestMessageReactionsAcrossAuthenticatedHubs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := newInstallations(t)
		a, b := n.add("Alice", "Friday"), n.add("Bob", "Kira")
		room := n.connect(a, b)
		a.say(room, "Looks good")
		n.until("numbered message on both sides", func() bool { return len(a.lines(room)) == 2 && len(b.lines(room)) == 2 })
		id := a.lines(room)[1].ID
		n.until("unread before reactions", func() bool { r, _ := b.row(room); return r.Unread == 1 })
		before, _ := b.row(room)
		put := func(i *installation, path, chat, action string) {
			t.Helper()
			i.ok(nil, "PUT", path, map[string]string{"chat": chat, "target_id": id, "emoji": "👍", "action": action})
		}
		has := func(i *installation, chat string, count int) bool {
			var page proto.RowsPage
			i.ok(&page, "GET", "/api/v1/rows?set=reaction/assistant", nil)
			for _, s := range page.Sets {
				for _, r := range s.Rows {
					if r.ID != chat+"\n"+id {
						continue
					}
					var value struct {
						Reactions []struct {
							Emoji  string
							Actors []string
						}
					}
					if err := json.Unmarshal(r.Row, &value); err != nil {
						t.Fatal(err)
					}
					return len(value.Reactions) == 1 && value.Reactions[0].Emoji == "👍" && len(value.Reactions[0].Actors) == count
				}
			}
			return count == 0 && len(page.Sets) == 1
		}
		path := "/api/v1/rooms/" + room + "/reactions"
		for range 2 {
			put(a, path, "", "add")
			put(b, path, "", "add")
			put(a, "/api/v1/assistant/reactions", "local/main", "add")
		}
		n.until("two distinct sides and private Main row", func() bool {
			return has(a, room, 2) && has(b, room, 2) && has(a, "local/main", 1) && has(b, "local/main", 0)
		})
		for range 2 {
			put(b, path, "", "remove")
			put(a, "/api/v1/assistant/reactions", "local/main", "remove")
		}
		n.until("both saw removal", func() bool { return has(a, room, 1) && has(b, room, 1) && has(a, "local/main", 0) })
		after, _ := b.row(room)
		if before.Rev != after.Rev || before.Unread != after.Unread || a.woken()+b.woken() != 0 || len(a.lines(room)) != 2 || len(b.lines(room)) != 2 {
			t.Fatalf("room changed: %+v -> %+v; wakes %d/%d", before, after, a.woken(), b.woken())
		}
		t.Logf("unread %d -> %d; lines 2 -> 2; wakes %d/%d; sync HTTP 200 x %d", before.Unread, after.Unread, a.woken(), b.woken(), n.wire.count(200))
	})
}
