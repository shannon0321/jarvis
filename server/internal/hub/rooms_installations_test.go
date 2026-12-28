package hub

// Two people's installations, each a hub with its manager, database and computer, joined only through the address each
// hub reports: its TLS port, which a colleague reaches from an address the hub does not trust. Every request that
// crosses and its answer are kept, and every test ends by looking for anything private in them.

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant"
	"github.com/shannon0321/jarvis/server/internal/assistant/rooms/roomstest"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/egressguard"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// awayFrom is where a colleague's calls come from, to their host: an address on the internet (RFC 5737).
const awayFrom = "203.0.113.7:50123"

type installations struct {
	t     *testing.T
	clock *roomstest.Clock // the shared chats' time, moved by the test
	wire  wireLog
	all   []*installation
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
	db        *db.DB            // the manager's
	private   map[string]string // what must never cross from here: what it is → the words
	offline   atomic.Bool       // the TLS port refuses connections
	id        string            // the assistant on the hub the owner's requests name, "" for the default
}

func newInstallations(t *testing.T) *installations {
	n := &installations{t: t, clock: roomstest.NewClock(time.Now())}
	t.Cleanup(n.keptPrivate) // added first, so it runs after every server closed
	return n
}

// keptPrivate fails the test when anything private of an installation crossed.
func (n *installations) keptPrivate() {
	crossed := n.wire.text()
	for _, i := range n.all {
		for what, words := range i.private {
			if words == "" {
				n.t.Errorf("%s's %s: no word to look for", i.name, what)
			} else if strings.Contains(crossed, words) {
				n.t.Errorf("%s's %s crossed: %q", i.name, what, words)
			}
		}
	}
}

// add is one installation: name is its owner's, assistantName its assistant's.
func (n *installations) add(name, assistantName string) *installation {
	t := n.t
	t.Helper()
	ctx := context.Background()
	lower := strings.ToLower(name)
	i := &installation{net: n, name: name, assistant: assistantName, owner: rand.Text(), secretKey: t.TempDir() + "/secret.key"}
	h := newTestHub(t)
	st, err := db.Open(ctx, dbtest.Path(t), db.HubSet)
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
	if err := st.CreateDeviceToken(ctx, db.DeviceToken{ID: "web-" + lower, Role: roleFull, Kind: "web", Name: "Web"}, hashToken(i.owner)); err != nil {
		t.Fatal(err)
	}

	// The hub's own TLS certificate and what it says of where it is reached, at a name of its own.
	h.cfg.Public.TLSListen = "127.0.0.1:0"
	h.public.addresses = func() ([]localAddress, error) { return nil, nil }
	if err := h.refreshTLS(time.Now()); err != nil {
		t.Fatal(err)
	}
	handler := idleBodies(h.routes())
	i.app = httptest.NewServer(handler)
	t.Cleanup(i.app.Close)
	i.front = httptest.NewUnstartedServer(n.wire.record(fromAway(handler)))
	i.front.Listener = gate{i.front.Listener, &i.offline}
	i.front.TLS = &tls.Config{Certificates: []tls.Certificate{*h.public.certificate}}
	i.front.Config.ErrorLog = log.New(io.Discard, "", 0)
	i.front.StartTLS()
	t.Cleanup(i.front.Close)
	_, port, _ := net.SplitHostPort(i.front.Listener.Addr().String())
	h.cfg.Public.Advertise = []string{"https://" + lower + ".example.test:" + port}
	h.public.port = i.front.Listener.Addr().(*net.TCPAddr).Port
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

// fromAway is next as a colleague reaches it: from an address the hub does not trust.
func fromAway(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.Clone(r.Context())
		r.RemoteAddr = awayFrom
		next.ServeHTTP(w, r)
	})
}

// reach lets the calls reach the test's hubs under their names; the guard is the manager's otherwise.
func reach(o egressguard.Options) egressguard.Options {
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
		o.RoomClock, o.RoomEgress, o.SecretKey = i.net.clock, reach, i.secretKey
	})
	i.manager = dialAssistant(i.net.t, i.hub, i.app.URL, true)
	i.private["manager's credential "+i.manager.token] = i.manager.token
}

// gate closes every connection while off, as a network that lost the computer would.
type gate struct {
	net.Listener
	off *atomic.Bool
}

func (g gate) Accept() (net.Conn, error) {
	for {
		c, err := g.Listener.Accept()
		if err != nil || !g.off.Load() {
			return c, err
		}
		_ = c.Close()
	}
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

// lines are the lines of a chat as its owner reads them.
func (i *installation) lines(room string) []assistantwire.RoomLineView {
	i.net.t.Helper()
	var out assistantwire.RoomLines
	i.ok(&out, http.MethodGet, "/api/v1/rooms/"+room+"/lines?limit=100", nil)
	return out.Lines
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

// until moves the shared chats' time on, a step at a time, until ok.
func (n *installations) until(what string, ok func() bool) {
	n.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !ok(); {
		if time.Now().After(deadline) {
			n.t.Fatalf("not in time: %s", what)
		}
		n.clock.Advance(100 * time.Millisecond)
		time.Sleep(time.Millisecond)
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
	i.private["room's credential in a body"] = `"` + minted.Token + `"`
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
	return room, credential
}

// another is a second assistant of i's owner on the same hub, with a database of its own.
func (i *installation) another(id, assistantName string) *installation {
	t := i.net.t
	t.Helper()
	store, err := db.Open(context.Background(), dbtest.Path(t), db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)
	token, err := i.hub.createBusToken(context.Background(), id, assistantName)
	if err != nil {
		t.Fatal(err)
	}
	testServiceOptions.Store(i.hub, func(o *assistant.Options) {
		o.ID, o.RoomClock, o.RoomEgress, o.SecretKey = id, i.net.clock, reach, t.TempDir()+"/secret.key"
	})
	second := &installation{net: i.net, name: i.name, assistant: assistantName, hub: i.hub, app: i.app, front: i.front, owner: i.owner,
		node: i.node, computer: i.computer, private: i.private, id: id, db: store}
	second.manager = dialAssistantWithStores(t, i.hub, i.app.URL, true, store, nil, func(o *assistant.BusOptions) { o.ID, o.Token = id, token })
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
	n := newInstallations(t)
	alice, bob := n.add("Alice", "Friday"), n.add("Bob", "Kira")
	room := n.connect(alice, bob)
	for _, side := range []*installation{alice, bob} {
		row, _ := side.row(room)
		if len(row.People) != 2 || row.People[0].Name != side.name || row.People[0].Assistant != side.assistant {
			t.Fatalf("%s sees %+v", side.name, row.People)
		}
	}

	alice.say(room, "Could you check the rollout order?")
	n.until("Bob has Alice's line", func() bool { return len(bob.said(room)) == 1 })
	bob.say(room, "Yes, after lunch.")
	n.bothHave(room, alice, bob, "2 Could you check the rollout order?", "3 Yes, after lunch.") // line 1 says they connected
	// What crossed is what the test looks at: the lines went to the host from away, and came back.
	crossed := n.wire.text()
	for _, words := range []string{"Could you check the rollout order?", "Yes, after lunch.", `"name":"Alice"`, `"assistant":"Kira"`, "Authorization: Bearer "} {
		if !strings.Contains(crossed, words) {
			t.Errorf("%q is not in what crossed", words)
		}
	}
}

// wireLog keeps every request that crossed between the installations and its answer, headers included, as text: a
// compressed answer unpacked.
type wireLog struct {
	mu       sync.Mutex
	crossed  bytes.Buffer
	statuses []int
}

// count is how many answers of status crossed.
func (l *wireLog) count(status int) (n int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, s := range l.statuses {
		if s == status {
			n++
		}
	}
	return n
}

func (l *wireLog) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.crossed.String()
}

func (l *wireLog) add(head string, headers http.Header, body []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.crossed.WriteString(head + "\n")
	_ = headers.Write(&l.crossed)
	l.crossed.Write(body)
	l.crossed.WriteString("\n")
}

func (l *wireLog) record(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			body = append(body, "unread: "+err.Error()...)
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		l.add(r.Method+" "+r.URL.String()+" Host: "+r.Host, r.Header, body)
		rec := &recorded{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		answer := rec.body.Bytes()
		if w.Header().Get("Content-Encoding") == "gzip" {
			if z, err := gzip.NewReader(bytes.NewReader(answer)); err == nil {
				answer, _ = io.ReadAll(z)
			}
		}
		l.add(fmt.Sprint("answer ", rec.status), w.Header(), answer)
		l.mu.Lock()
		l.statuses = append(l.statuses, rec.status)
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
