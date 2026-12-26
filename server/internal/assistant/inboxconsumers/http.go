package inboxconsumers

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

const (
	defaultRuns, maxRuns = 5, 50
	// The Inbox view's codes for a request it cannot read and an item it does not have.
	codeInvalid = "inbox_invalid"
	codeNoItem  = "inbox_item_not_found"
	codeNoRun   = "inbox_run_not_found"
)

// RegisterRoutes mounts the consumers' routes (assistantwire inbox_consumers.go) onto handle. Each is the owner's own.
func (d *Domain) RegisterRoutes(handle func(string, http.HandlerFunc)) {
	owner := func(fn http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !assistantwire.FullRole(r) {
				apierr.WriteCode(w, http.StatusForbidden, "forbidden", errors.New("this credential cannot use the inbox"))
				return
			}
			fn(w, r)
		}
	}
	handle(assistantwire.InboxFlowRoute, owner(func(w http.ResponseWriter, r *http.Request) {
		v, err := d.Flow(r.Context())
		if err != nil {
			writeUnavailable(w)
			return
		}
		apierr.WriteJSON(w, v)
	}))
	handle(assistantwire.InboxFlowRunsRoute, owner(d.handleRuns))
	handle(assistantwire.InboxItemDeliverRoute, owner(func(w http.ResponseWriter, r *http.Request) {
		v, err := d.Send(r.Context(), r.PathValue("id"))
		if err != nil {
			writeErr(w, err)
			return
		}
		apierr.WriteJSON(w, v)
	}))
	handle(assistantwire.InboxRunRetryRoute, owner(func(w http.ResponseWriter, r *http.Request) {
		v, err := d.Retry(r.Context(), r.PathValue("run_id"))
		if err != nil {
			writeErr(w, err)
			return
		}
		apierr.WriteJSON(w, v)
	}))
	handle(assistantwire.InboxRulePauseRoute, owner(d.setPaused(true)))
	handle(assistantwire.InboxRuleResumeRoute, owner(d.setPaused(false)))
}

func (d *Domain) setPaused(paused bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var request assistantwire.InboxRulePause
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		if err := dec.Decode(&request); err != nil || dec.Decode(new(json.RawMessage)) != io.EOF || strings.TrimSpace(request.RuleID) == "" {
			writeInvalid(w, "rule_id is required")
			return
		}
		if paused && !slices.ContainsFunc(d.deps.Rules.InboxObserveRules(), func(rule hookwire.RuleConfig) bool { return rule.ID == request.RuleID }) {
			apierr.WriteCode(w, http.StatusNotFound, "inbox_rule_not_found", i18n.Err("assistant-inboxview.err_no_rule", nil))
			return
		}
		st := d.deps.Store()
		if st == nil || st.SetInboxRulePaused(r.Context(), request.RuleID, paused, d.deps.Clock.Now()) != nil {
			writeUnavailable(w)
			return
		}
		d.Signal()
		d.changed(r.Context())
		apierr.WriteJSON(w, request)
	}
}

func (d *Domain) handleRuns(w http.ResponseWriter, r *http.Request) {
	rule, limit := r.URL.Query().Get("rule_id"), defaultRuns
	if s := r.URL.Query().Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > maxRuns {
			writeInvalid(w, "limit must be 1 to 50")
			return
		}
		limit = n
	}
	if rule == "" {
		writeInvalid(w, "rule_id is required")
		return
	}
	v, err := d.Runs(r.Context(), rule, limit)
	if err != nil {
		writeUnavailable(w)
		return
	}
	apierr.WriteJSON(w, v)
}

func writeErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errNoItem):
		apierr.WriteCode(w, http.StatusNotFound, codeNoItem, i18n.Err("assistant-inboxview.err_not_found", nil))
	case errors.Is(err, errNoRun):
		apierr.WriteCode(w, http.StatusNotFound, codeNoRun, i18n.Err("assistant-inboxview.err_no_run", nil))
	default:
		writeUnavailable(w)
	}
}

func writeInvalid(w http.ResponseWriter, detail string) {
	apierr.WriteCode(w, http.StatusBadRequest, codeInvalid, i18n.Err("assistant-inboxview.err_invalid", i18n.Args{"detail": detail}))
}

func writeUnavailable(w http.ResponseWriter) {
	apierr.WriteCode(w, http.StatusServiceUnavailable, assistantwire.CodeInboxUnavailable, i18n.Err("assistant-inboxview.err_unavailable", nil))
}
