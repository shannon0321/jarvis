package cuadriver

import (
	"errors"
	"testing"
)

func TestTheDriverStatusOutputIsRead(t *testing.T) {
	t.Parallel()
	if v := Version("cua-driver 0.38.0\n"); v != "0.38.0" {
		t.Fatal(v)
	}
	if !DaemonRunning("Cua Driver daemon is running\n  socket: …") || DaemonRunning("Cua Driver daemon is not running") {
		t.Fatal("status")
	}
	if a, s := Permissions(`{"accessibility": true, "screen_recording": false, "source": {}}`); a != "granted" || s != "missing" {
		t.Fatal(a, s)
	}
	if a, s := Permissions(`{"daemon_running": false, "reason": "No CuaDriver daemon is running"}`); a != "unknown" || s != "unknown" {
		t.Fatal("without the daemon neither is known:", a, s)
	}
	if !Ended(errors.New("cua-driver click: session has ended")) || Ended(errors.New("cua-driver click: timed out")) {
		t.Fatal("ended")
	}
}
