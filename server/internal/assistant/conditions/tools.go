package conditions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

type Authorize func(context.Context, *Probe) error

func (d *Domain) Tool(ctx context.Context, owner Ref, name string, args json.RawMessage, authorize Authorize, base func() string, manager string) (any, error) {
	switch name {
	case "watch_register":
		var in struct {
			Probe
			Timeout  int64  `json:"timeout_seconds"`
			Change   bool   `json:"wake_on_change"`
			Expected string `json:"equals_json"`
		}
		if err := decode(name, args, &in); err != nil {
			return nil, err
		}
		if in.Expected != "" {
			in.Equals = json.RawMessage(in.Expected)
		}
		timeout := duration(in.Timeout, 3600)
		if err := Validate(in.Probe, timeout); err != nil {
			return nil, err
		}
		var callback *url.URL
		if in.Kind == "webhook" {
			u, err := url.Parse(base())
			if err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
				return nil, errors.New("the hub needs a public URL before it can issue a callback")
			}
			callback = u.JoinPath(assistantwire.ConditionCallback)
		}
		if err := authorize(ctx, &in.Probe); err != nil {
			return nil, err
		}
		w, token, err := d.Register(ctx, owner, in.Probe, timeout, in.Change || in.Kind == "file" && in.Action == "mtime")
		if err != nil {
			return nil, err
		}
		out := struct {
			assistantwire.WatchSummary
			CallbackURL string `json:"callback_url,omitempty"`
		}{WatchSummary: w.WatchSummary}
		if callback != nil {
			callback.RawQuery = url.Values{"token": {token}, assistantwire.ManagerQuery: {manager}}.Encode()
			out.CallbackURL = callback.String()
		}
		return out, nil
	case "watch_list":
		if err := decode(name, args, &struct{}{}); err != nil {
			return nil, err
		}
		if _, err := d.snapshot(ctx); err != nil {
			return nil, err
		}
		return nonNil(d.Watches(ctx, owner, "")), nil
	case "watch_cancel":
		var in struct {
			ID string `json:"watch_id"`
		}
		if err := decode(name, args, &in); err != nil {
			return nil, err
		}
		return map[string]string{"watch_id": in.ID}, d.Cancel(ctx, owner, in.ID)
	case "lease_acquire":
		var in struct {
			assistantwire.ResourceRequest
			TTL  int64 `json:"ttl_seconds"`
			Wait int64 `json:"wait_seconds"`
		}
		if err := decode(name, args, &in); err != nil {
			return nil, err
		}
		lease, err := d.Acquire(ctx, owner, in.ResourceRequest, duration(in.TTL, 300), duration(in.Wait, 3600))
		return lease.LeaseSummary, err
	case "lease_renew", "lease_release":
		var in struct {
			ID string `json:"lease_id"`
		}
		if err := decode(name, args, &in); err != nil {
			return nil, err
		}
		if name == "lease_release" {
			return map[string]string{"lease_id": in.ID}, d.Release(ctx, owner, in.ID)
		}
		lease, err := d.Renew(ctx, owner, in.ID)
		return lease.LeaseSummary, err
	case "lease_list":
		var in struct {
			Key string `json:"key"`
		}
		if err := decode(name, args, &in); err != nil {
			return nil, err
		}
		if _, err := d.snapshot(ctx); err != nil {
			return nil, err
		}
		return nonNil(d.Leases(ctx, in.Key, "")), nil
	}
	return nil, errors.New("unknown condition tool")
}

func duration(value, fallback int64) time.Duration {
	if value == 0 {
		value = fallback
	}
	if value < 0 || value > int64(maxLifetime/time.Second) {
		return -1
	}
	return time.Duration(value) * time.Second
}

func decode(name string, raw json.RawMessage, out any) error {
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	if len(raw) > MaxBody {
		return errors.New("tool arguments exceed the size limit")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		var schema struct {
			Properties map[string]json.RawMessage
		}
		_ = json.Unmarshal(prompts.Tool(name).InputSchema, &schema)
		fields := slices.Sorted(maps.Keys(schema.Properties))
		if len(fields) == 0 {
			return fmt.Errorf("%w. %s takes no arguments", err, name)
		}
		return fmt.Errorf("%w. %s accepts only %s", err, name, strings.Join(fields, ", "))
	}
	if decoder.Decode(new(any)) != io.EOF {
		return errors.New("unexpected data after the JSON value")
	}
	return nil
}

func nonNil[T any](values []T) []T {
	if values == nil {
		return []T{}
	}
	return values
}
