package doctor

import (
	"errors"
	"slices"
	"testing"
)

// A shell-form hook's program is its command line's first word; an exec-form one's ("args" given) is its command as it
// is, spaces included.
func TestConfigCommandsBothForms(t *testing.T) {
	t.Parallel()
	b := []byte(`{"hooks": {
		"Stop": [{"hooks": [{"type": "command", "command": "'/opt/my dir/personad' hook"}]}],
		"SessionStart": [{"hooks": [{"type": "command", "command": "/opt/my dir/persona-node", "args": ["hook"]}]}],
		"Notification": [{"hooks": [{"type": "command", "command": "/opt/no args", "args": []}]}]
	}}`)
	got := configCommands(b)
	slices.Sort(got)
	if want := []string{"/opt/my dir/persona-node", "/opt/my dir/personad", "/opt/no args"}; !slices.Equal(got, want) {
		t.Fatalf("configCommands = %q, want %q", got, want)
	}
}

func TestDoctorRepairsOnlyRecoverableAntigravityMCP(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, status, state string
		err                 error
	}{
		{name: "empty configuration", status: DoctorWarn, state: "missing"},
		{name: "damaged configuration", status: DoctorFail, err: errors.New("invalid MCP JSON")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d := testDoctor()
			home := t.TempDir()
			opts := DoctorOptions{Dir: home, AgyHome: home, ClaudeConfigDir: home}
			current := false
			d.cfg.AgyMCP = func(_, _, _ string, fix bool) (bool, error) {
				if fix {
					if tt.err != nil {
						t.Error("doctor attempted to overwrite invalid MCP JSON")
					}
					current = true
				}
				return current, tt.err
			}
			wantStatus(t, d.Run(t.Context(), opts), agyMCPCheck, tt.status, tt.state)
			opts.Fix = true
			got := d.Run(t.Context(), opts)
			if tt.err == nil {
				wantStatus(t, got, agyMCPCheck, DoctorOK, "current")
			} else {
				wantStatus(t, got, agyMCPCheck, tt.status, tt.state)
			}
			if fixed := slices.Contains(got.Fixed, agyMCPCheck); fixed != (tt.err == nil) {
				t.Fatalf("unexpected doctor fixes: %v", got.Fixed)
			}
		})
	}
}
