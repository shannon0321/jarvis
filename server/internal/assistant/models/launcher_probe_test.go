package models

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type probeNodes struct {
	mu     sync.Mutex
	checks []string
	answer func(ctx context.Context, model string) (proto.LauncherCheck, error)
}

func (n *probeNodes) CheckLauncher(ctx context.Context, machine, launcher, model string) (proto.LauncherCheck, error) {
	n.mu.Lock()
	n.checks = append(n.checks, machine+"/"+launcher+"/"+model)
	n.mu.Unlock()
	return n.answer(ctx, model)
}

func TestALaunchersTestChecksEveryModelAtOnceAndSumsThemUpWithoutSecrets(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	var waiting sync.WaitGroup
	waiting.Add(3)
	nodes := &probeNodes{answer: func(ctx context.Context, model string) (proto.LauncherCheck, error) {
		waiting.Done()
		<-release // every check is in flight before any answers: they run at once
		switch model {
		case "m-ok":
			return proto.LauncherCheck{OK: true, Model: model, Millis: 40}, nil
		case "m-quota":
			return proto.LauncherCheck{Model: model, Error: "API Error: 403 {\"error\":{\"type\":\"usage_limit\"}}"}, nil
		}
		<-ctx.Done()
		return proto.LauncherCheck{}, ctx.Err()
	}}
	db := profileTestStore{}
	d := New(Dependencies{Store: func() Store { return db }, Probe: noopProbeSource{}, Nodes: nodes, Now: time.Now})
	d.modelProbe = 20 * time.Millisecond
	if err := db.PutSetting(t.Context(), ManagedLaunchersKey, []StoredLauncher{{Name: "gateway", Models: []proto.ProviderModel{
		{ID: "m-ok", Efforts: []string{"low", "high"}}, {ID: "m-quota", NoEffort: true}}}}); err != nil {
		t.Fatal(err)
	}
	go func() { waiting.Wait(); close(release) }()
	res := d.ManageLaunchers(t.Context(), assistantwire.ToolCall{MachineID: "box", SessionID: "main"},
		json.RawMessage(`{"key":"launchers","action":"test","value":{"name":"gateway","models":["m-ok","m-quota","m-slow","m-ok"]}}`), LauncherControl{}, i18n.Default)
	var out struct {
		OK, Failed []string
		Results    []ProbeResult
	}
	if res.IsError || json.Unmarshal([]byte(res.Content[0].Text), &out) != nil {
		t.Fatalf("%+v", res)
	}
	if strings.Join(out.OK, ",") != "m-ok" || strings.Join(out.Failed, ",") != "m-quota,m-slow" || len(out.Results) != 3 {
		t.Fatalf("summary %+v", out)
	}
	ok, quota, slow := out.Results[0], out.Results[1], out.Results[2]
	if ok.Status != "ok" || !ok.Capabilities["effort"].Supported || strings.Join(ok.Capabilities["effort"].Levels, ",") != "low,high" {
		t.Errorf("ok: %+v", ok)
	}
	if quota.Status != "403" || quota.Capabilities["effort"].Supported || !strings.Contains(quota.Error, "usage_limit") {
		t.Errorf("quota: %+v", quota)
	}
	if slow.Status != ErrKindTimeout || slow.Capabilities != nil {
		t.Errorf("slow: %+v", slow)
	}
	for _, bad := range []string{`{"name":""}`, `{"name":"gateway","models":["a b"]}`, `{"name":"gateway","secret":"x"}`} {
		res := d.ManageLaunchers(t.Context(), assistantwire.ToolCall{MachineID: "box"}, json.RawMessage(`{"key":"launchers","action":"test","value":`+bad+`}`), LauncherControl{}, i18n.Default)
		if !res.IsError {
			t.Errorf("%s accepted", bad)
		}
	}
	nodes.answer = func(context.Context, string) (proto.LauncherCheck, error) {
		return proto.LauncherCheck{}, errors.New("launcher_missing")
	}
	res = d.ManageLaunchers(t.Context(), assistantwire.ToolCall{MachineID: "box"}, json.RawMessage(`{"key":"launchers","action":"test","value":{"name":"elsewhere"}}`), LauncherControl{}, i18n.Default)
	if res.IsError || !strings.Contains(res.Content[0].Text, "launcher_missing") || !strings.Contains(nodes.checks[len(nodes.checks)-1], "box/elsewhere/") {
		t.Errorf("an unmanaged launcher's default model: %+v", res)
	}
}
