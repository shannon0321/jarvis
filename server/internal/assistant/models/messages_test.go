package models

import "testing"

func TestMessagesCatalogLimitsAndNegativeEffort(t *testing.T) {
	ms, _, ok := parseModelsList([]byte(`{"data":[{"id":"example","max_input_tokens":512000,"max_tokens":32000,"capabilities":{"effort":{"supported":false},"image_input":{"supported":true}}}]}`))
	if !ok || len(ms) != 1 || ms[0].ContextWindow != 512000 || ms[0].MaxOutputTokens != 32000 || !ms[0].NoEffort || ms[0].ImageInput == nil || !*ms[0].ImageInput {
		t.Fatalf("%+v", ms)
	}
}
