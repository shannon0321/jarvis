package node

import (
	"context"
	"github.com/shannon0321/jarvis/server/internal/node/gates"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// gateRelayFor bounds one relayed call: the manager's own bound and the way there and back.
const gateRelayFor = 75 * time.Second

// relay sends a call the proxy let through for a relayed gate (proto.CommandGate.Relay, #12904) to the manager, which
// owns the extension's socket and puts the credentials on it (gate.relay), and answers what the extension said. path is
// the call's path past the base, as the script sent it; allowed the request headers the gate lets through.
func (p *gateProxy) relay(ctx context.Context, n *Node, w http.ResponseWriter, r *http.Request, command, path string, allowed []string) {
	peer := n.peer
	if peer == nil {
		gateRefuse(w, http.StatusServiceUnavailable, command+" is not available: this computer is not connected to the hub.")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, proto.GateRelayMaxBody+1))
	if err != nil {
		gateRefuse(w, http.StatusBadRequest, "Could not read the whole request: "+err.Error())
		return
	}
	if len(body) > proto.GateRelayMaxBody {
		gateRefuse(w, http.StatusRequestEntityTooLarge, "The request is too large (at most "+strconv.Itoa(proto.GateRelayMaxBody>>20)+" MiB).")
		return
	}
	params := proto.GateRelayParams{Command: command, Method: r.Method, Path: path, Query: r.URL.RawQuery, Body: body,
		Header: map[string][]string{}}
	for name, vs := range r.Header {
		if gates.PassHeader(name, allowed) {
			params.Header[name] = vs
		}
	}
	ctx, cancel := context.WithTimeout(ctx, gateRelayFor)
	defer cancel()
	var ans proto.GateRelayAnswer
	if err := peer.Call(ctx, proto.MethodGateRelay, params, &ans); err != nil {
		gateRefuse(w, http.StatusBadGateway, command+" API is unreachable: "+err.Error())
		return
	}
	if ans.Status < 100 || ans.Status > 999 {
		gateRefuse(w, http.StatusBadGateway, "The "+command+" API gave no valid response.")
		return
	}
	for k, vs := range ans.Header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(ans.Body)))
	w.WriteHeader(ans.Status)
	_, _ = w.Write(ans.Body)
}
