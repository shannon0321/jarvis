package tasks

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestHomeDirKey(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ dir, home, real, want string }{
		{"/srv/home/me/src", "/home/me", "/srv/home/me", "/home/me/src"},
		{"/srv/home/me/", "/home/me", "/srv/home/me", "/home/me"},
		{"/home/me/src/", "/home/me", "/srv/home/me", "/home/me/src"},
		{"/srv/home/meow/src", "/home/me", "/srv/home/me", "/srv/home/meow/src"},
		{"/srv/home/me/src", "/home/me", "", "/srv/home/me/src"},
		{"/srv/home/me/src", "", "/srv/home/me", "/srv/home/me/src"},
		{`d:/profiles/me/trees/x`, `C:\Users\me`, `D:\Profiles\me`, `C:\USERS\ME\TREES\X`},
		{`C:\Users\me\trees\x\`, `C:\Users\me`, `D:\Profiles\me`, `C:\USERS\ME\TREES\X`},
		{`D:\Profiles\me\x`, "/home/me", `D:\Profiles\me`, `D:\PROFILES\ME\X`},
	} {
		if got := HomeDirectoryKey(c.dir, c.home, c.real); got != c.want {
			t.Errorf("HomeDirectoryKey(%q, %q, %q) = %q, want %q", c.dir, c.home, c.real, got, c.want)
		}
	}
}

func TestTaskCheckoutRefusalKeepsTheNodeCode(t *testing.T) {
	t.Parallel()
	data, _ := json.Marshal(map[string]string{"path": "/wt/app/left", "branch": "task/x"})
	node := &rpc.Error{Code: proto.CodeCheckoutDirty, Message: "dirty", Data: data}
	err := ownCheckoutRefusal(node)
	var re *rpc.Error
	if err == nil || !errors.As(err, &re) || re.Code != proto.CodeCheckoutDirty || !strings.Contains(err.Error(), "/wt/app/left") {
		t.Fatalf("refusal = %v", err)
	}
	if ownCheckoutRefusal(errors.New("other")) != nil || ownCheckoutRefusal(&rpc.Error{Code: "worktree_failed"}) != nil {
		t.Fatal("an unclassified failure must fall back to creation")
	}
	if !nodePathWithin("/wt/app/task-x", "/wt/app") || nodePathWithin("/wt/app-other", "/wt/app") ||
		!nodePathWithin(`c:\WT\app\x`, `C:\wt\app`) || nodePathWithin("/wt/app", "") {
		t.Fatal("nodePathWithin")
	}
}
