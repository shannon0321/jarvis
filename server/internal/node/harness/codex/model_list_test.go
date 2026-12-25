package codex

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
)

func TestCodexModelListPreservesNativeEfforts(t *testing.T) {
	t.Parallel()
	models, err := ReadModels(t.Context(), func(_ context.Context, method string, _, out any) error {
		if method != "model/list" {
			t.Fatalf("app-server method = %q", method)
		}
		return json.Unmarshal([]byte(`{"data":[
			{"model":"gpt-6.2-sol","id":"sol","defaultReasoningEffort":"low","supportedReasoningEfforts":[
				{"reasoningEffort":"low"},{"reasoningEffort":"medium"},{"reasoningEffort":"high"},
				{"reasoningEffort":"xhigh"},{"reasoningEffort":"max"},{"reasoningEffort":"ultra"}]},
			{"model":"only-low","defaultReasoningEffort":"low","supportedReasoningEfforts":[{"reasoningEffort":"low"}]},
			{"model":"no-effort","supportedReasoningEfforts":[]}
		]}`), out)
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"gpt-6.2-sol", "sol"} {
		model := models[id]
		if !slices.Equal(model.Levels, []string{"low", "medium", "high", "xhigh", "max", "ultra"}) || model.Default != "low" {
			t.Errorf("%s = %+v", id, model)
		}
	}
	if model := models["only-low"]; !slices.Equal(model.Levels, []string{"low"}) || model.Default != "low" {
		t.Errorf("only-low = %+v", model)
	}
	if model := models["no-effort"]; len(model.Levels) != 0 || model.Default != "" {
		t.Errorf("no-effort = %+v", model)
	}
}
