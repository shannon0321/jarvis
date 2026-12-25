package models

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// ModelProbeTimeout bounds each model's check in a launchers test: whether it answers at all, not a task.
const ModelProbeTimeout = 8 * time.Second

// modelProbeMost is how many models one launchers test checks, all at once.
const modelProbeMost = 8

var probeHTTPStatus = lazyre.New(`\b([45]\d\d)\b`)

type probeRequest struct {
	Name   string   `json:"name"`
	Models []string `json:"models"`
}

// parseProbe reads a launchers test call ({"name", "models"?}); test false for any other action.
func parseProbe(raw []byte) (req probeRequest, test, ok bool) {
	var call struct {
		Key    string          `json:"key"`
		Action string          `json:"action"`
		Value  json.RawMessage `json:"value"`
	}
	if len(raw) > 1<<20 || json.Unmarshal(raw, &call) != nil || call.Action != "test" {
		return req, false, false
	}
	strict := jsonv2.RejectUnknownMembers(true)
	if call.Key != "launchers" || len(call.Value) == 0 || jsonv2.Unmarshal(call.Value, &req, strict) != nil {
		return req, true, false
	}
	req.Name = strings.TrimSpace(req.Name)
	models := req.Models[:0]
	for _, m := range req.Models {
		if m = strings.TrimSpace(m); m != "" && !slices.Contains(models, m) {
			models = append(models, m)
		}
	}
	req.Models = models
	valid := req.Name != "" && len(req.Models) <= modelProbeMost && !slices.ContainsFunc(req.Models, func(m string) bool { return !proto.ValidModelID(m) })
	return req, true, valid
}

// ProbeEffort is what a launcher's catalog says of a model's effort levels (capabilities.effort).
type ProbeEffort struct {
	Supported bool     `json:"supported"`
	Levels    []string `json:"levels,omitempty"`
}

// ProbeResult is one model's check in a launchers test: ok, timeout, the HTTP status its error names, else the
// error's kind; the error in one clipped line; and its effort levels when the launcher's catalog lists the model.
type ProbeResult struct {
	Model        string                 `json:"model"`
	OK           bool                   `json:"ok"`
	Status       string                 `json:"status"`
	Error        string                 `json:"error,omitempty"`
	Millis       int                    `json:"millis,omitempty"`
	Capabilities map[string]ProbeEffort `json:"capabilities,omitempty"`
}

// probeLauncher is persona_settings launchers test: every named model of launcher (none: its default) checked at
// once on machine, each within the probe timeout, and summed up in one result with no secret in it.
func (d *Domain) probeLauncher(ctx context.Context, machine string, req probeRequest) proto.ToolResult {
	stored, _ := d.ReadStoredLaunchers(ctx)
	var catalog []proto.ProviderModel
	if i := slices.IndexFunc(stored, func(l StoredLauncher) bool { return l.Name == req.Name }); i >= 0 {
		catalog = stored[i].Models
	}
	models := req.Models
	if len(models) == 0 {
		models = []string{""}
	}
	timeout := d.modelProbe
	if timeout <= 0 {
		timeout = ModelProbeTimeout
	}
	observed, _ := d.Health(ctx, machine, req.Name)
	results := make([]ProbeResult, len(models))
	var wg sync.WaitGroup
	for i, model := range models {
		wg.Go(func() {
			probe, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			results[i] = d.checkModel(probe, machine, req.Name, model, catalog)
		})
	}
	wg.Wait()
	ok, failed := []string{}, []string{}
	for _, r := range results {
		if r.OK { // what works now takes back the record of its failure, as the apps' Test does
			observed = d.RecordTestPassed(ctx, machine, req.Name, proto.LauncherCheck{Model: r.Model, Millis: r.Millis}, observed)
			ok = append(ok, r.Model)
		} else {
			failed = append(failed, r.Model)
		}
	}
	return proto.TextResult(launcherJSON(map[string]any{"launcher": req.Name, "machine": machine, "ok": ok, "failed": failed, "results": results}), false)
}

// CheckModel is launcher's one-word check of model ("" its default) on machine within ctx, as a launchers test reports
// each model: ok, timeout, the HTTP status its error names, else the error's kind, and the error in one clipped line.
func (d *Domain) CheckModel(ctx context.Context, machine, launcher, model string) ProbeResult {
	return d.checkModel(ctx, machine, launcher, model, nil)
}

func (d *Domain) checkModel(ctx context.Context, machine, launcher, model string, catalog []proto.ProviderModel) ProbeResult {
	res, err := d.nodes.CheckLauncher(ctx, machine, launcher, model)
	return probeResult(model, res, probeErr(err, ctx.Err()), catalog)
}

func probeErr(err, deadline error) error {
	if errors.Is(deadline, context.DeadlineExceeded) {
		return deadline
	}
	return err
}

func probeResult(model string, res proto.LauncherCheck, err error, catalog []proto.ProviderModel) ProbeResult {
	out := ProbeResult{Model: model, OK: err == nil && res.OK, Millis: res.Millis}
	if out.Model == "" {
		out.Model = res.Model
	}
	text := res.Error
	if err != nil {
		text = err.Error()
	}
	switch {
	case out.OK:
		out.Status = "ok"
	case errors.Is(err, context.DeadlineExceeded):
		out.Status = ErrKindTimeout
	default:
		out.Error = textfmt.LauncherErrorSummary(text, 160)
		if m := probeHTTPStatus.FindStringSubmatch(text); m != nil {
			out.Status = m[1]
		} else {
			out.Status = res.Kind
			if out.Status == "" {
				out.Status = ClassifyLauncherError(text)
			}
		}
	}
	if i := slices.IndexFunc(catalog, func(m proto.ProviderModel) bool { return m.ID == out.Model }); i >= 0 {
		out.Capabilities = map[string]ProbeEffort{"effort": {Supported: !catalog[i].NoEffort, Levels: catalog[i].Efforts}}
	}
	return out
}
