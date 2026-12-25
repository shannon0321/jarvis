package node

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/gates"
	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The command gates' credentials stay in the node (#1317). An assistant process gets, for a gate with Auth, its
// BaseEnv pointing at this proxy (http://127.0.0.1:<port>/<key>, a key of its own that goes when the process ends)
// and none of the credentials. The proxy adds them and holds every request to the gate's rules, however it was sent
// (the gated command, curl, a script): allow goes, deny is refused, and a call to confirm goes only once, after
// larkCheck let that very call through (the phone confirmed it, or "Always allow in this session" covers it). Printing the
// environment so yields an address that works on this machine only and skips nothing.
//
// In a conversation in a space every write goes that way, whatever the rules say: the address of
// a process started in a space is marked so when it is opened, and a write there goes only with the grant larkCheck
// gave it after the phone confirmed, as larkCheck itself holds it. Reads go as everywhere.
//
// The proxy also sees what the API answered. A write it forwarded that came back 2xx is told to the manager
// (proto.MethodLarkSent), which keeps it in the sent-as-user ledger with how the gate let it through (docs/extensions/connectors.md
// "Sent as the user", #5278): the gate decides before the command runs and cannot know whether it sent. What does not
// pass here is not in the ledger: lark-cli carries its own credentials, and a gate without Auth puts them in the
// command's environment.
//
// The report also carries the id the API's answer gave for the message the write made (LarkSent.MessageRef), so that a
// row can name it. The proxy only watches the answer on its way to the
// command: it keeps a copy of its first gates.ReplyMax bytes and reads the id from the copy once the answer has been
// passed on. What the command gets is what the API sent, as it came and when it came.

const (
	// gateBodyMax: the most of a JSON body read to match it to the rules and to what was confirmed.
	gateBodyMax = 4 << 20
	// gateTextMost: the most of a write's words (characters) told to the manager for the ledger.
	gateTextMost = 4000
	// gateReportsMax: reports to the manager in flight at once. A flood of allowed writes does not pile up goroutines
	// behind a slow manager: one over the limit waits up to gateReportWait for a place, then is logged and not told.
	gateReportsMax = 32
	gateReportWait = time.Second
	// gateReportFor: how long a report may take.
	gateReportFor = 15 * time.Second
)

type gateProxy struct {
	// cur is the Node whose config (credentials, rules) requests go by: the last to use the proxy, the one serving
	// the hub now.
	cur atomic.Pointer[Node]

	mu     sync.Mutex
	ln     net.Listener
	keys   map[string]gateKey // key → the gate's command and the conversation its process was started for
	grants *gates.Grants
	// spaces: the conversations known to be in a space (markSpace). A conversation does not change space, so one
	// stays in it, and only the ones in a space are kept.
	spaces map[string]struct{}

	// reporting holds a slot for each report to the manager in flight (gateReportsMax).
	reporting chan struct{}

	// effect carries allowed effect commands' calls with their credentials (broker); effectCmds are the configured
	// effect commands as the manager last listed them, at effectAt (Node.effectCommands).
	effect     *gates.Broker
	effectCmds []proto.EffectCommand
	effectAt   time.Time
}

// broker is the effect commands' credential broker (gates.Broker), made at its first use.
func (p *gateProxy) broker() *gates.Broker {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.effect == nil {
		p.effect = gates.NewBroker(gates.BrokerDeps{Listen: func() (net.Listener, error) { return osproc.Listen("tcp", "127.0.0.1:0") }})
	}
	return p.effect
}

// gateKey is what an address at the proxy stands for.
type gateKey struct {
	command string
	// session is the conversation the process was started for ("" when none is known). The assistant's process serves
	// one, so a write a rule allowed belongs to it.
	session string
	// space: the process was started in a space. Decided once, from the directory the node started it in,
	// when its address is opened: the address stays with that one process, so it never serves another space.
	space bool
}

func newGateProxy() *gateProxy {
	return &gateProxy{grants: gates.NewGrants(time.Now), keys: map[string]gateKey{}, reporting: make(chan struct{}, gateReportsMax)}
}

// gates is the gate proxy, made at its first use (it listens once a process needs it, open). A resident node has one
// for the process (assistantKeeper): the conversations it keeps from one connection to the next keep their
// addresses, and a call the next connection's Node lets through is the one they send. Otherwise it is the Node's.
func (n *Node) gates() *gateProxy {
	var p *gateProxy
	if k := n.keeper; k != nil {
		k.mu.Lock()
		if k.gp == nil {
			k.gp = newGateProxy()
		}
		p = k.gp
		k.mu.Unlock()
	} else {
		n.mu.Lock()
		if n.gp == nil {
			n.gp = newGateProxy()
		}
		p = n.gp
		n.mu.Unlock()
	}
	p.cur.Store(n)
	return p
}

// openIn gives one process of the assistant, the one started for session ("" when that is not known yet: nameAddr gives
// it later), its own address for command's gate: the base to put in its BaseEnv, and release, which takes the address
// back when the process ends. space says whether the process is in a space.
func (p *gateProxy) openIn(command, session string, space bool) (base string, release func(), err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ln == nil {
		ln, err := osproc.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			if ln, err = osproc.Listen("tcp", "[::1]:0"); err != nil {
				return "", nil, err
			}
		}
		p.ln = ln
		srv := &http.Server{Handler: p, ReadHeaderTimeout: 30 * time.Second, ErrorLog: log.New(io.Discard, "", 0)}
		go func() { _ = srv.Serve(ln) }()
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", nil, err
	}
	key := hex.EncodeToString(b)
	p.keys[key] = gateKey{command: command, session: session, space: space}
	return "http://" + p.ln.Addr().String() + "/" + key, func() {
		p.mu.Lock()
		delete(p.keys, key)
		p.mu.Unlock()
	}, nil
}

// nameAddr says which conversation the address base stands for, when it was opened for a process that did not know its
// conversation yet (a new Codex conversation has an id only once its thread starts). An address that has one keeps it.
func (p *gateProxy) nameAddr(base, session string) {
	if session == "" {
		return
	}
	key := base[strings.LastIndex(base, "/")+1:]
	p.mu.Lock()
	defer p.mu.Unlock()
	if gk, ok := p.keys[key]; ok && gk.session == "" {
		gk.session = session
		p.keys[key] = gk
	}
}

// markSpace notes that session is a conversation in a space (larkCheck asks spaceSession).
func (p *gateProxy) markSpace(session string) {
	if session == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.spaces == nil {
		p.spaces = map[string]struct{}{}
	}
	p.spaces[session] = struct{}{}
}

// spaceSession says whether session was noted as a conversation in a space: the space its process was started in.
func (p *gateProxy) spaceSession(session string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.spaces[session]
	return ok && session != ""
}

// close stops listening (tests; the node's proxy lives as long as the node).
func (p *gateProxy) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ln != nil {
		_ = p.ln.Close()
		p.ln = nil
	}
}

// ServeHTTP is a request of a gated command's (or anything else the assistant runs) to its API.
func (p *gateProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	key, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.EscapedPath(), "/"), "/")
	p.mu.Lock()
	gk, ok := p.keys[key]
	p.mu.Unlock()
	command := gk.command
	n := p.cur.Load()
	if !ok || n == nil {
		http.NotFound(w, r)
		return
	}
	cfg := n.assistantLark(r.Context())
	gi := slices.IndexFunc(cfg.Gates, func(g proto.CommandGate) bool { return g.Command == command && g.Auth != nil })
	if gi < 0 {
		gateRefuse(w, http.StatusServiceUnavailable, command+" is not available: the extension that provides it is turned off, or the hub gave it no credentials.")
		return
	}
	g := cfg.Gates[gi]
	var up *url.URL
	if !g.Relay { // a relayed gate's API is the extension's socket at the manager (gate.relay, #12904)
		var err error
		up, err = url.Parse(g.Env[g.BaseEnv])
		if err != nil || up.Host == "" || up.Scheme != "http" && up.Scheme != "https" {
			gateRefuse(w, http.StatusServiceUnavailable, command+" has no usable API address (the extension gave none, or a wrong one).")
			return
		}
	}
	restPath, err := url.PathUnescape("/" + rest)
	if err != nil {
		gateRefuse(w, http.StatusBadRequest, "Bad path: "+err.Error())
		return
	}
	// The call as larkCheck reads `<command> METHOD PATH`: the path past the base, without the gate's prefix.
	c := gates.Call{Gate: gi, Method: strings.ToUpper(r.Method), Path: strings.TrimPrefix(restPath, g.PathPrefix), Query: r.URL.RawQuery}
	if !strings.HasPrefix(c.Path, "/") {
		c.Path = "/" + c.Path
	}
	var body []byte
	isJSON := false
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt == "application/json" || strings.HasSuffix(mt, "+json") {
		if body, err = io.ReadAll(io.LimitReader(r.Body, gateBodyMax+1)); err != nil {
			gateRefuse(w, http.StatusBadRequest, "Could not read the whole request: "+err.Error())
			return
		}
		isJSON = len(body) <= gateBodyMax // longer: no rule's body matches it, nor does a body confirmed
		if isJSON {
			c.Body = string(body)
			// All of the body is in hand, so it goes on from here and not from the server's: once the proxy begins to
			// answer, net/http closes the server's body and a read of it fails, and the transport does read it, past the
			// body's length, to see that there was no more. Where that read comes after the API's answer has begun, the
			// failed read closes the connection to the API with the answer half read.
			r.Body = io.NopCloser(bytes.NewReader(body))
		} else {
			r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(body), gateRest(r, len(body))))
		}
	} else if r.ContentLength > 0 {
		// Not read here: it goes on from the server's, to the length it says and no further (see gateRest).
		r.Body = gateBody{gateRest(r, 0), r.Body}
	}
	decision := p.grants.Authorize(
		gates.ProxyAddress{Command: command, Session: gk.session, Space: gk.space}, cfg, c, body, isJSON)
	if !decision.Allowed {
		if decision.RequiresApproval {
			gateNeedsPhone(w, command, c)
		} else {
			gateRefuse(w, http.StatusForbidden, "This operation is not allowed by the configuration ("+c.Method+" "+c.Path+").")
		}
		return
	}
	sw := &statusWriter{ResponseWriter: w}
	if !gates.LarkRead(c) {
		sw.reply = &gates.ReplyCopy{}
	}
	// Told once the answer has been passed on, also when ReverseProxy gives up on its body halfway (it panics with
	// http.ErrAbortHandler then): the API had taken the write by the time it answered 2xx. A client that went away
	// before the API answered leaves no 2xx, and whether the API executed the call is not known: nothing is told.
	defer func() {
		if sw.status/100 == 2 && !gates.LarkRead(c) {
			p.reportSent(n, proto.LarkSent{Command: command, Method: c.Method, Path: c.Path, SessionID: decision.Session, LetThrough: decision.Through}, body, isJSON, sw.reply)
		}
	}()
	if g.Relay {
		p.relay(r.Context(), n, sw, r, command, restPath, g.Headers)
		return
	}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			out := pr.Out
			out.URL.Scheme, out.URL.Host, out.Host = up.Scheme, up.Host, up.Host
			out.URL.Path = strings.TrimSuffix(up.Path, "/") + restPath
			out.URL.RawPath = strings.TrimSuffix(up.EscapedPath(), "/") + "/" + rest
			out.URL.RawQuery = r.URL.RawQuery
			for name := range out.Header {
				if !gates.PassHeader(name, g.Headers) {
					out.Header.Del(name)
				}
			}
			if out.Header.Get("Origin") != "" { // the script names its base as the origin: the API knows its own
				out.Header.Set("Origin", up.Scheme+"://"+up.Host)
			}
			out.Header.Set(g.Auth.Header, gates.AuthValue(g.Auth.Value, g.Env))
		},
		FlushInterval: -1, // streams (events, long polls) go as they come
		ErrorLog:      log.New(io.Discard, "", 0),
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			gateRefuse(w, http.StatusBadGateway, command+" API is unreachable: "+err.Error())
		},
	}
	rp.ServeHTTP(sw, r)
}

// gateBody is a request's body on its way to the API: what is read of it, and the server's body to close.
type gateBody struct {
	io.Reader
	io.Closer
}

// gateRest is what is left of the request's body after got bytes of it were read, no more than its Content-Length says.
// The transport reads once past the length of a body it sends, to see that there was no more, and that read must end
// here and not reach the server's body: net/http closes that as soon as the proxy begins to answer, and a read of it
// then fails and closes the connection to the API with the answer half read. A body of unknown length (chunked) goes
// on as it is: it is sent to its end, and nothing reads past that.
func gateRest(r *http.Request, got int) io.Reader {
	if r.ContentLength < 0 {
		return r.Body
	}
	return io.LimitReader(r.Body, max(r.ContentLength-int64(got), 0))
}

// statusWriter keeps the status the API answered with, which ReverseProxy writes through it, and, for a write (reply is
// set), a copy of the start of a JSON answer. Unwrap lets the response controller reach the real writer for flushing
// (streams go as they come) and upgrades.
type statusWriter struct {
	http.ResponseWriter
	status int
	reply  *gates.ReplyCopy
}

func (s *statusWriter) WriteHeader(code int) {
	if code >= 200 && s.status == 0 { // not an informational 1xx before the answer
		s.answered(code)
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.answered(http.StatusOK)
	}
	n, err := s.ResponseWriter.Write(b)
	s.reply.Add(b[:n]) // only what the command got, after it got it
	return n, err
}

func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// answered notes the status the API answered with, and starts copying the body when it is a 2xx JSON one of a write.
func (s *statusWriter) answered(code int) {
	s.status = code
	if s.reply != nil && code/100 == 2 && gateJSON(s.Header().Get("Content-Type")) {
		s.reply.Start(strings.ToLower(strings.TrimSpace(s.Header().Get("Content-Encoding"))))
	}
}

// gateJSON says whether a Content-Type is JSON's (the gate reads a request's body by the same words).
func gateJSON(contentType string) bool {
	mt, _, _ := mime.ParseMediaType(contentType)
	return mt == "application/json" || strings.HasSuffix(mt, "+json")
}

// reportSent tells the manager of a write the API took. It runs once the API's answer has gone to the command and does
// not wait for the manager's: the words it said come from the body when it was JSON (proto.WrittenText), the id of the
// message from the copy of the answer's start (gates.ReplyCopy), and a report that fails is only logged, the write is done all
// the same. At most gateReportsMax are in flight, the one over waiting up to gateReportWait for a place; a node without
// a hub has nobody to tell.
func (p *gateProxy) reportSent(n *Node, s proto.LarkSent, body []byte, isJSON bool, reply *gates.ReplyCopy) {
	peer := n.peer
	if peer == nil {
		return
	}
	wait := time.NewTimer(gateReportWait)
	defer wait.Stop()
	select {
	case p.reporting <- struct{}{}:
	case <-wait.C:
		n.logger.Printf("assistant: gate proxy: %s %s: too many reports in flight, not told of it", s.Method, s.Path)
		return
	}
	go func() {
		defer func() { <-p.reporting }()
		if isJSON {
			s.Text = proto.WrittenText(body, gateTextMost)
		}
		s.MessageRef = reply.MessageRef()
		body = nil // the call below can take a while: the request body is let go of, as messageRef let go of the copy of the answer
		ctx, cancel := context.WithTimeout(context.Background(), gateReportFor)
		defer cancel()
		if err := peer.Call(ctx, proto.MethodLarkSent, s, nil); err != nil { // never the words it said
			n.logger.Printf("assistant: gate proxy: telling the manager of %s %s: %v", s.Method, s.Path, err)
		}
	}()
}

// gateNeedsPhone refuses a call that goes only after the user confirmed it on the phone, and says how to ask.
func gateNeedsPhone(w http.ResponseWriter, command string, c gates.Call) {
	gateRefuse(w, http.StatusForbidden, "This operation needs the user to confirm it on their phone first ("+c.Method+" "+c.Path+"): send it as its own `"+command+
		" METHOD PATH [BODY]` command, not inside a script, loop or $(…); the confirmation card goes to the user's phone, and only a confirmed call goes through.")
}

// gateRefuse answers for the proxy, in JSON as the APIs do: the gated command prints it, so the model reads why.
func gateRefuse(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg, "from": "persona gate"})
}
