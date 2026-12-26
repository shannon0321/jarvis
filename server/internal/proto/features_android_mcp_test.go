package proto

import (
	"encoding/json"
	"testing"
)

func TestAndroidStatusAndBuiltinLaunchAreAdditive(t *testing.T) {
	legacy, err := json.Marshal(MCPSourceLaunch{Command: []string{"/example"}})
	if err != nil || string(legacy) != `{"command":["/example"]}` {
		t.Fatalf("legacy source launch = %s, err = %v", legacy, err)
	}

	var launch MCPSourceLaunch
	if err := json.Unmarshal([]byte(`{"builtin":"android","future":true}`), &launch); err != nil || launch.Builtin != "android" {
		t.Fatalf("built-in launch = %+v, err = %v", launch, err)
	}

	var status AndroidStatus
	if err := json.Unmarshal([]byte(`{"enabled":true,"ready":false,"state":"locked","connection":"usb","locked":true,"authorized":true}`), &status); err != nil ||
		status.State != AndroidLocked || status.Connection != "usb" || status.Locked == nil || !*status.Locked ||
		status.Authorized == nil || !*status.Authorized {
		t.Fatalf("Android status = %+v, err = %v", status, err)
	}
	if err := json.Unmarshal([]byte(`{"state":"future"}`), &status); err != nil || status.State != "future" {
		t.Fatalf("future Android state = %q, err = %v", status.State, err)
	}
}
