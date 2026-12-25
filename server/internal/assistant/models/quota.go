package models

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/quota"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

const quotaFresh = time.Minute

type QuotaSource interface {
	Gateway(ctx context.Context, name, machine string) (Gateway, error)
	ReadQuota(ctx context.Context, name string, gateway Gateway) (quota.Report, error)
}

type Gateway struct {
	BaseURL string
	Machine string
}

type QuotaEntry struct {
	Report  quota.Report
	Machine string
	Cause   error // why there is no report, for people in the language of the request reading it
	At      time.Time
}

type quotaCache struct {
	mu sync.Mutex
	m  map[string]QuotaEntry
}

func (c *quotaCache) get(name string, now time.Time) (QuotaEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[name]
	return e, ok && now.Sub(e.At) < quotaFresh
}

func (c *quotaCache) put(name string, e QuotaEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]QuotaEntry{}
	}
	c.m[name] = e
}

var (
	errNoGateway  = i18n.Err("assistant-models_launchers.no_gateway")
	errNoLauncher = errors.New("no such launcher")
)

// Quota reads (or recalls) one launcher's quota; machine picks which machine reads a ~/.zshrc launcher. An
// error is this request's failure (no such launcher, the machine offline, the hub away); a gateway that has nothing to
// read or says no is an entry with its cause.
func (d *Domain) Quota(ctx context.Context, name, machine string, refresh bool) (QuotaEntry, error) {
	if e, ok := d.quotas.get(name, d.now()); ok && !refresh && (machine == "" || machine == e.Machine) {
		return e, nil
	}
	e := QuotaEntry{At: d.now()}
	gw, err := d.quota.Gateway(ctx, name, machine)
	var re *rpc.Error
	switch {
	case errors.As(err, &re) && re.Code == assistantwire.CodeNoLauncher:
		return QuotaEntry{}, errNoLauncher
	case errors.As(err, &re) && re.Code == assistantwire.CodeMachineOffline:
		return QuotaEntry{}, apierr.ErrOffline
	case errors.As(err, &re) && re.Code == assistantwire.CodeNoGateway:
		e.Cause = errNoGateway
	case err != nil:
		e.Cause = err
	}
	if err == nil {
		e.Machine = gw.Machine
		report, err := d.quota.ReadQuota(ctx, name, gw)
		if err != nil {
			if errors.As(err, &re) && re.Code == assistantwire.CodeAssistantOffline {
				return QuotaEntry{}, err
			}
			if !strings.Contains(err.Error(), quota.ErrUnsupported.Error()) && ctx.Err() != nil {
				return QuotaEntry{}, err // cancelled: nothing to remember
			}
			e.Cause = err
		} else {
			e.Report = report
		}
	}
	d.quotas.put(name, e)
	return e, nil
}

func (e QuotaEntry) Unsupported() bool {
	return e.Cause != nil && (strings.Contains(e.Cause.Error(), quota.ErrUnsupported.Error()) || errors.Is(e.Cause, errNoGateway))
}
