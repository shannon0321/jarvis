// Package browserlogin exchanges the administrator password for a web device.
package browserlogin

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/db/hubstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

type PasswordStore interface {
	AdminPasswordHash(context.Context) (string, error)
}

type Store interface {
	PasswordStore
	BrowserPasswords(context.Context) (admin, connection bool, err error)
	IssueAdminDevice(ctx context.Context, verifiedHash string, device hubstore.DeviceToken, tokenHash string) (bool, error)
}

var _ Store = (*hubstore.Store)(nil)

type State struct {
	PasswordLoginEnabled      bool `json:"password_login_enabled"`
	ConnectionPasswordEnabled bool `json:"connection_password_enabled"`
}

type Credential struct {
	ID    string `json:"id"`
	Token string `json:"token"`
}

type Dependencies struct {
	Now    func() time.Time
	Check  func(hash, password string) bool
	Device func(name string) (device hubstore.DeviceToken, token, hash string)
	Secure func(*http.Request) bool
}

type Domain struct {
	deps   Dependencies
	limits limits
}

func New(deps Dependencies) *Domain {
	return &Domain{deps: deps, limits: limits{sources: make(map[netip.Prefix]attempts)}}
}

// ReadJSON rejects fields from a different sign-in method, including plaintext
// passwords sent to the connection password proof endpoints.
func ReadJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil || d.Decode(new(any)) != io.EOF {
		apierr.WriteCode(w, 400, "bad_request", i18n.Err("hub-password_login.invalid_request"))
		return false
	}
	return true
}

func unavailable(w http.ResponseWriter) {
	apierr.WriteCode(w, 503, "unavailable", i18n.Err("hub-password_login.unavailable"))
}

func limited(w http.ResponseWriter, wait time.Duration) {
	seconds := int((wait + time.Second - 1) / time.Second)
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	body := apierr.CodeBody(w, 429, "rate_limited", i18n.Err("hub-password_login.rate_limited"))
	body["retry_after"] = seconds
	apierr.WriteBody(w, 429, body)
}

// Verify returns the verified hash for conditional device issuance. Both
// sign-in paths share admission. The admin UI also tracks its configured limits.
func (d *Domain) Verify(w http.ResponseWriter, r *http.Request, store PasswordStore, password string, onMismatch func(*http.Request)) string {
	key := source(r)
	if wait := d.limits.begin(key, d.deps.Now()); wait > 0 {
		limited(w, wait)
		return ""
	}
	hash, err := store.AdminPasswordHash(r.Context())
	if err != nil || hash == "" {
		d.limits.finish(key, d.deps.Now(), unchecked)
		if err != nil {
			unavailable(w)
		} else {
			apierr.WriteCode(w, 409, "not_set", i18n.Err("hub-password_login.admin_not_set"))
		}
		return ""
	}
	if d.deps.Check(hash, password) {
		d.limits.finish(key, d.deps.Now(), matched)
		return hash
	}
	wait := d.limits.finish(key, d.deps.Now(), mismatch)
	if onMismatch != nil {
		onMismatch(r)
	}
	if wait > 0 {
		limited(w, wait)
	} else {
		apierr.WriteCode(w, 401, "bad_password", i18n.Err("hub-password_login.incorrect"))
	}
	return ""
}

// Register uses the password mux's central-hub, transport, origin and drain checks.
func (d *Domain) Register(mux *http.ServeMux, store Store) {
	serve := func(fn http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !d.deps.Secure(r) {
				apierr.WriteCode(w, 403, "tls_required", i18n.Err("hub-password_login.tls_required"))
				return
			}
			if store == nil {
				unavailable(w)
				return
			}
			fn(w, r)
		}
	}
	mux.HandleFunc("GET /api/v1/auth/password/browser", serve(func(w http.ResponseWriter, r *http.Request) {
		admin, connection, err := store.BrowserPasswords(r.Context())
		if err != nil {
			unavailable(w)
			return
		}
		apierr.WriteJSON(w, State{PasswordLoginEnabled: admin, ConnectionPasswordEnabled: connection})
	}))
	mux.HandleFunc("POST /api/v1/auth/password/browser", serve(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Password string `json:"password"`
			Name     string `json:"name"`
		}
		if !ReadJSON(w, r, &in) {
			return
		}
		hash := d.Verify(w, r, store, in.Password, nil)
		if hash == "" {
			return
		}
		name := strings.TrimSpace(in.Name)
		if name == "" || len([]rune(name)) > 80 {
			name = i18n.T(i18n.OfWriter(w), "hub-password_login.browser")
		}
		device, token, tokenHash := d.deps.Device(name)
		issued, err := store.IssueAdminDevice(r.Context(), hash, device, tokenHash)
		if err != nil {
			unavailable(w)
			return
		}
		if !issued {
			apierr.WriteCode(w, 401, "bad_password", i18n.Err("hub-password_login.incorrect"))
			return
		}
		apierr.WriteJSON(w, Credential{ID: device.ID, Token: token})
	}))
}
