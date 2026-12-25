package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	engine "github.com/shannon0321/jarvis/server/internal/knowledge"
	"github.com/shannon0321/jarvis/server/internal/knowledgemcp"
)

func (d *Domain) StatusText(ctx context.Context) (string, error) {
	status, err := d.store.Status(ctx)
	if err != nil {
		return "", errUnavailable
	}
	raw, err := json.Marshal(status)
	return string(raw), err
}

// Register exposes owner-only configuration. The response contains status
// and the revision fence, with repository location and credentials omitted.
func (d *Domain) Register(handle func(string, http.HandlerFunc), full func(http.ResponseWriter, *http.Request) bool) {
	mcp := func(w http.ResponseWriter, r *http.Request) {
		if !d.HTTPEnabled() {
			http.NotFound(w, r)
			return
		}
		if full(w, r) {
			knowledgemcp.New(d.store, "http", r.Header.Get(assistantwire.DeviceNameHeader)).ServeHTTP(w, r)
		}
	}
	handle(assistantwire.KnowledgeMCPPost, mcp)
	handle(assistantwire.KnowledgeMCPGet, mcp)
	rules := func(w http.ResponseWriter, r *http.Request) {
		if full(w, r) {
			d.serveRules(w, r)
		}
	}
	handle(assistantwire.KnowledgeRulesGet, rules)
	handle(assistantwire.KnowledgeRulesPost, rules)
	handle(assistantwire.KnowledgePageGet, func(w http.ResponseWriter, r *http.Request) {
		if full(w, r) {
			d.servePage(w, r)
		}
	})
	handle(assistantwire.KnowledgeStoreGet, func(w http.ResponseWriter, r *http.Request) {
		if full(w, r) {
			d.status(w, r)
		}
	})
	handle(assistantwire.KnowledgeStorePut, func(w http.ResponseWriter, r *http.Request) {
		if !full(w, r) {
			return
		}
		cfg, err := readConfig(http.MaxBytesReader(w, r.Body, 16<<10))
		if err == nil {
			err = d.Configure(r.Context(), cfg)
		}
		switch {
		case errors.Is(err, errConfigChanged):
			apierr.WriteCode(w, http.StatusConflict, "knowledge_config_changed", err)
		case err != nil:
			apierr.WriteCode(w, http.StatusBadRequest, "knowledge_config_invalid", err)
		default:
			d.status(w, r)
		}
	})
}

var (
	errConfigInvalid = i18n.Err("assistant-knowledge.config_invalid")
	errConfigChanged = i18n.Err("assistant-knowledge.config_changed")
)

// readConfig reads a configuration as PUT …/knowledge/store takes it: its fields and nothing else (no credentials).
func readConfig(r io.Reader) (assistantwire.KnowledgeStoreConfig, error) {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	var cfg assistantwire.KnowledgeStoreConfig
	if err := dec.Decode(&cfg); err != nil {
		return cfg, errConfigInvalid
	}
	return cfg, nil
}

func storeOf(cfg assistantwire.KnowledgeStoreConfig) engine.Store {
	return engine.Store{Mode: cfg.Mode, Path: cfg.Checkout, Remote: cfg.RemoteName, URL: cfg.RemoteURL, Branch: cfg.Branch}
}

// DecodeConfig reads a configuration as the route does (persona_settings knowledge.store) and refuses, before anything
// is touched, what Configure would: a mode that is neither, a checkout that is no absolute path, an option for a branch
// or remote, a URL with a user or password in it.
func (d *Domain) DecodeConfig(raw json.RawMessage) (assistantwire.KnowledgeStoreConfig, error) {
	cfg, err := readConfig(bytes.NewReader(raw))
	if err == nil && d.store.Check(storeOf(cfg)) != nil {
		err = errConfigInvalid
	}
	return cfg, err
}

// Configure mounts or changes the store at the revision the caller read (the route and knowledge.store): a store
// changed meanwhile is errConfigChanged, one refused errConfigInvalid.
func (d *Domain) Configure(ctx context.Context, cfg assistantwire.KnowledgeStoreConfig) error {
	err := d.store.Reconfigure(ctx, storeOf(cfg), cfg.Revision)
	switch {
	case errors.Is(err, engine.ErrStoreRevision):
		return errConfigChanged
	case err != nil:
		return errConfigInvalid
	}
	return nil
}

func (d *Domain) status(w http.ResponseWriter, r *http.Request) {
	out, err := d.store.Status(r.Context())
	if err != nil {
		apierr.WriteCode(w, http.StatusServiceUnavailable, "knowledge_store_unavailable", i18n.Err("assistant-knowledge.store_unavailable"))
		return
	}
	apierr.WriteJSON(w, assistantwire.KnowledgeStoreStatus(out))
}
