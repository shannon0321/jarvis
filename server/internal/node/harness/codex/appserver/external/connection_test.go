package external

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
)

type initializationFixture struct {
	reported string
	method   string
	acked    bool
}

func (f *initializationFixture) Call(_ context.Context, method string, _ any, result any) error {
	f.method = method
	reply, err := json.Marshal(map[string]string{"codexHome": f.reported})
	if err != nil {
		return err
	}
	return json.Unmarshal(reply, result)
}

func (f *initializationFixture) AcknowledgeInitialization() error {
	f.acked = true
	return nil
}

func TestCodexInitializeChecksTheAdvertisedHomeBeforeAcknowledging(t *testing.T) {
	t.Parallel()
	owner, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	expected := filepath.Join(owner, ".codex")
	tests := []struct {
		name, reported       string
		verified, acked, bad bool
	}{
		{name: "matching", reported: expected, verified: true, acked: true},
		{name: "legacy", acked: true},
		{name: "other home", reported: filepath.Join(owner, "other"), bad: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			wire := &initializationFixture{reported: test.reported}
			verified, err := Initialize(t.Context(), wire, "test", owner, expected)
			if verified != test.verified || (err != nil) != test.bad || wire.acked != test.acked || wire.method != "initialize" {
				t.Fatalf("home verified=%v, error=%v, acknowledged=%v, method=%q", verified, err, wire.acked, wire.method)
			}
		})
	}
}
