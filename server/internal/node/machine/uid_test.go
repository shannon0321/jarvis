package machine

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMachineUIDIsMadeOnceAndKept(t *testing.T) {
	dir := t.TempDir()
	first, err := LoadMachineUID(dir)
	if err != nil || !uidPattern.MatchString(first) {
		t.Fatalf("uid %q, %v", first, err)
	}
	st, err := os.Stat(MachineUIDPath(dir))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %v, %v", st.Mode().Perm(), err)
	}
	again, err := LoadMachineUID(dir)
	if err != nil || again != first {
		t.Fatalf("second load %q, want %q (%v)", again, first, err)
	}
	reset, err := ResetMachineUID(dir)
	if err != nil || reset == first || !uidPattern.MatchString(reset) {
		t.Fatalf("reset %q (old %q), %v", reset, first, err)
	}
	if now, _ := LoadMachineUID(dir); now != reset {
		t.Fatalf("after reset %q, want %q", now, reset)
	}
}

func TestMachineUIDReplacesGarbage(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(MachineUIDPath(dir), []byte("not-a-uuid\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	uid, err := LoadMachineUID(dir)
	if err != nil || !uidPattern.MatchString(uid) {
		t.Fatalf("uid %q, %v", uid, err)
	}
}

func TestMachineUIDLoadsLegacyFileWithoutRewriting(t *testing.T) {
	dir := t.TempDir()
	const uid = "01234567-89ab-4def-8abc-0123456789ab"
	const stored = uid + "\n"
	legacyPath := filepath.Join(dir, "machine-uid")
	if err := os.WriteFile(legacyPath, []byte(stored), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := LoadMachineUID(dir)
	if err != nil || got != uid {
		t.Fatalf("legacy uid %q, want %q: %v", got, uid, err)
	}
	read, err := os.ReadFile(legacyPath)
	if err != nil || string(read) != stored {
		t.Fatalf("legacy storage changed to %q: %v", read, err)
	}
}
