package peera2a

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/extwire"
)

const maxReportBody = 8 << 20

// registerV1Routes mounts the A2A v1.0 routes (assistantwire a2a_v1.go): the owner's, and the reverse pull-lease
// ones a credential bound to the peer may call.
func (d *Domain) registerV1Routes(handle func(string, http.HandlerFunc), owner func(http.HandlerFunc) http.HandlerFunc) {
	handle(assistantwire.A2AAttachRoute, owner(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ID string `json:"credential_id"`
		}
		if !decode(w, r, &in) {
			return
		}
		err := d.attachGrant(r.Context(), r.PathValue("id"), in.ID)
		reply(w, map[string]bool{"ok": err == nil}, err)
	}))
	handle(assistantwire.A2ADiscoverRoute, owner(func(w http.ResponseWriter, r *http.Request) {
		var in DiscoverRequest
		if !decode(w, r, &in) {
			return
		}
		out, err := d.Discover(r.Context(), in)
		reply(w, out, err)
	}))
	handle(assistantwire.A2APeerApproveRoute, owner(func(w http.ResponseWriter, r *http.Request) {
		var in ApproveRequest
		if !decode(w, r, &in) {
			return
		}
		out, err := d.ApproveCard(r.Context(), r.PathValue("id"), in)
		reply(w, out, err)
	}))
	handle(assistantwire.A2APeerTestRoute, owner(func(w http.ResponseWriter, r *http.Request) {
		out, err := d.TestPeer(r.Context(), r.PathValue("id"))
		reply(w, out, err)
	}))
	handle(assistantwire.A2ACredentialPutRoute, owner(func(w http.ResponseWriter, r *http.Request) {
		var in CredentialRequest
		if !decode(w, r, &in) {
			return
		}
		out, err := d.PutCredential(r.Context(), r.PathValue("id"), r.PathValue("scheme_id"), in)
		reply(w, out, err)
	}))
	handle(assistantwire.A2ACredentialDeleteRoute, owner(func(w http.ResponseWriter, r *http.Request) {
		if err := d.DeleteCredential(r.Context(), r.PathValue("id"), r.PathValue("scheme_id")); err != nil {
			writeErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	handle(assistantwire.A2ALeasePullRoute, func(w http.ResponseWriter, r *http.Request) {
		peer := r.PathValue("peer_id")
		if !leaseMay(r)(peer) {
			writeErr(w, newError(http.StatusForbidden, CodeForbidden, "this credential cannot pull peer "+peer+"'s tasks"))
			return
		}
		var in a2awire.LeasePullRequest
		if !decode(w, r, &in) {
			return
		}
		out, err := d.Pull(r.Context(), peer, in)
		reply(w, out, err)
	})
	handle(assistantwire.A2ALeaseRenewRoute, func(w http.ResponseWriter, r *http.Request) {
		may := leaseMay(r)
		if !may("") {
			writeErr(w, newError(http.StatusForbidden, CodeForbidden, "this credential cannot hold leases"))
			return
		}
		var in a2awire.LeaseRenewRequest
		if !decode(w, r, &in) {
			return
		}
		out, err := d.Renew(r.Context(), r.PathValue("task_id"), may, in)
		reply(w, out, err)
	})
	handle(assistantwire.A2ALeaseReportRoute, func(w http.ResponseWriter, r *http.Request) {
		may := leaseMay(r)
		if !may("") {
			writeErr(w, newError(http.StatusForbidden, CodeForbidden, "this credential cannot hold leases"))
			return
		}
		var in a2awire.LeaseReportRequest
		if !decodeLimit(w, r, &in, maxReportBody) {
			return
		}
		// A2AReceived judges the report's words before it is recorded.
		if err := d.admitLease(r.Context(), r.PathValue("task_id"), may, &in); err != nil {
			writeErr(w, err)
			return
		}
		out, err := d.Report(r.Context(), r.PathValue("task_id"), may, in)
		reply(w, out, err)
	})
}

// scopes are the scopes a scoped credential's request holds; nil for a full one.
func scopes(r *http.Request) []string {
	if assistantwire.FullRole(r) {
		return nil
	}
	if r.Header.Get(assistantwire.RoleHeader) != "scoped" {
		return []string{}
	}
	return append([]string{}, r.Header.Values(assistantwire.ScopesHeader)...)
}

// leaseMay says which peers' tasks a request may pull, renew and report: any for a full credential, the peers a
// scoped credential holds a2a.lease:<peer_id> for otherwise. Asked for "", it says whether it may hold any lease.
func leaseMay(r *http.Request) func(string) bool {
	held := scopes(r)
	if held == nil {
		return func(string) bool { return true }
	}
	peers, _ := extwire.A2APeers(held, extwire.ScopeA2ALease)
	return func(peer string) bool { return peer == "" && len(peers) > 0 || slices.Contains(peers, peer) }
}

// callbackMay says whose tasks a callback may report on (G1): any for a full credential or the legacy bare
// a2a.callback, the bound peers for a2a.callback:<peer_id>, none otherwise.
func callbackMay(r *http.Request) (func(string) bool, bool) {
	held := scopes(r)
	if held == nil {
		return nil, true
	}
	peers, every := extwire.A2APeers(held, extwire.ScopeA2ACallback)
	if every {
		return nil, true
	}
	return func(peer string) bool { return slices.Contains(peers, peer) }, len(peers) > 0
}

func decodeLimit(w http.ResponseWriter, r *http.Request, out any, limit int64) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	if err := dec.Decode(out); err != nil && !errors.Is(err, io.EOF) {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			apierr.WriteCode(w, http.StatusRequestEntityTooLarge, "payload_too_large", errors.New("request body is too large"))
			return false
		}
		writeErr(w, badRequest("invalid JSON request body: "+err.Error()))
		return false
	}
	return true
}
