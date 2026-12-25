package models

import (
	"context"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/quota"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

type quotaSource struct {
	reads int
	err   error
}

func (src *quotaSource) Gateway(_ context.Context, name, machine string) (Gateway, error) {
	if name == "local" {
		return Gateway{}, &rpc.Error{Code: assistantwire.CodeNoGateway}
	}
	return Gateway{Machine: machine, BaseURL: "https://gateway.example.com"}, nil
}

func (src *quotaSource) ReadQuota(context.Context, string, Gateway) (quota.Report, error) {
	src.reads++
	return quota.Report{}, src.err
}

func TestQuotaMachineRefreshAndExpiry(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	src := &quotaSource{}
	d := New(Dependencies{Quota: src, Now: func() time.Time { return now }})
	for _, step := range []struct {
		machine string
		refresh bool
		advance time.Duration
		want    string
		reads   int
	}{
		{machine: "one", want: "one", reads: 1},
		{want: "one", reads: 1},
		{machine: "two", want: "two", reads: 2},
		{machine: "two", refresh: true, want: "two", reads: 3},
		{machine: "two", advance: time.Minute - time.Nanosecond, want: "two", reads: 3},
		{machine: "two", advance: time.Nanosecond, want: "two", reads: 4},
	} {
		now = now.Add(step.advance)
		got, err := d.Quota(ctx, "launcher", step.machine, step.refresh)
		if err != nil || got.Machine != step.want || got.Cause != nil || src.reads != step.reads {
			t.Fatalf("after %+v: result %+v, error %v, reads %d", step, got, err, src.reads)
		}
	}
	noGateway, err := d.Quota(ctx, "local", "", false)
	if err != nil || !noGateway.Unsupported() || src.reads != 4 {
		t.Fatalf("no gateway: result %+v, error %v, reads %d", noGateway, err, src.reads)
	}
	src.err = quota.ErrUnsupported
	unsupported, err := d.Quota(ctx, "launcher", "two", true)
	if err != nil || !unsupported.Unsupported() || src.reads != 5 {
		t.Fatalf("unsupported: result %+v, error %v, reads %d", unsupported, err, src.reads)
	}
}
