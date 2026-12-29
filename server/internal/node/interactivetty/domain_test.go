package interactivetty

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/testhome"
	"github.com/shannon0321/jarvis/server/internal/ttyexec"
)

// The runner's private control socket is created below the process temporary directory.
func TestMain(m *testing.M) { os.Exit(testhome.Main(m.Run)) }

func TestUnauthorizedSocketRequestNeverUsesItsClaimedSession(t *testing.T) {
	t.Parallel()
	d := New(Dependencies{})
	r, err := json.Marshal(Request{SessionID: "unverified-session", Cwd: t.TempDir(), Command: "echo"})
	if err != nil {
		t.Fatal(err)
	}
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()
	socket := nodeclient.Request{Kind: ttyexec.Method, SessionID: "claimed-session", Input: r}
	reply := d.Handle(t.Context(), peer, socket, func(_ context.Context, actual net.Conn, wire nodeclient.Request) (string, context.Context) {
		if actual != peer || wire.SessionID != "claimed-session" {
			t.Fatal("authorization did not receive the original socket request")
		}
		return "", nil
	})
	if reply.Result != nil || !strings.Contains(reply.Error, "authorized local session") {
		t.Fatalf("reply = %+v", reply)
	}
}

func TestInvalidCommandsAreRejectedBeforeCreatingAPane(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "dir")
	tests := []struct {
		name   string
		change func(*Request)
	}{
		{"session", func(r *Request) { r.SessionID = "" }},
		{"directory", func(r *Request) { r.Cwd = "relative" }},
		{"command", func(r *Request) { r.Command = "" }},
		{"argument", func(r *Request) { r.Args = []string{"bad\x00argument"} }},
		{"environment", func(r *Request) { r.Env = []string{"missing-value"} }},
		{"hint", func(r *Request) { r.PromptHint = "prompt\nextra" }},
		{"title", func(r *Request) { r.Title = "\x1b[32m" }},
		{"length", func(r *Request) { r.Args = []string{strings.Repeat("x", requestLimit+1)} }},
	}
	d := New(Dependencies{})
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			r := Request{SessionID: "example-session", Cwd: dir, Command: "echo"}
			test.change(&r)
			if _, err := d.Run(t.Context(), r); err == nil || strings.Contains(err.Error(), "unavailable") {
				t.Fatalf("wanted validation error, got %v", err)
			}
		})
	}
}

type promptPane struct {
	TerminalHost
	visible string
}

func (p *promptPane) Read(context.Context, host.PaneRef, host.ReadOpts) (string, error) {
	return p.visible, nil
}

func TestTerminalWaitsOnlyWhileThePaneShowsAnInputPrompt(t *testing.T) {
	t.Parallel()
	pane := &promptPane{}
	var updates []ActiveTerminal
	d := New(Dependencies{TerminalHost: pane, OnStateChanged: func(_ string, s *ActiveTerminal) {
		updates = append(updates, *s)
	}})
	active := ActiveTerminal{Command: "sudo", PromptHint: "Password:"}
	if active.Status() != proto.StatusWorking {
		t.Fatal("starting sudo with a caller hint required input")
	}
	progress := "a90bdcf6ef5c: Verifying Checksum\nc8d909eaaeae: Pull complete\nd96e1700683d: Download complete\n"
	for _, tc := range []struct{ visible, wanted string }{
		{"", ""},
		{"$ sudo docker pull example.com/image", ""},
		{progress, ""},
		{progress, ""}, // polling the same output after a pause is not evidence
		{"[sudo] password for example: ", "Password:"},
		{"[sudo] password for example:\n" + progress, ""},
		{"Compiling image-client v1.2.3", ""},
		{"go: downloading example.com/module", ""},
		{"Continue installation? [y/N] ", "Confirmation (yes/no)"},
		{"Continue installation? [y/N] y\nInstalling...", ""},
		{"Continue connecting (yes/no/[fingerprint])?", "Confirmation (yes/no)"},
		{"Enter verification code:", "Verification code:"},
		{"Verification code: 123456", ""},
		{"Enter passphrase for key 'example-key':", "Password:"},
	} {
		pane.visible = tc.visible
		previous := active.Prompt
		before := len(updates)
		d.readPrompt(t.Context(), host.PaneRef{}, &active)
		if got := active.Prompt; got != tc.wanted || (active.Status() == proto.StatusBlocked) != (tc.wanted != "") {
			t.Errorf("screen %q: prompt=%q, status=%s, want prompt=%q", tc.visible, got, active.Status(), tc.wanted)
		}
		if changed := len(updates) != before; changed != (previous != tc.wanted) {
			t.Errorf("screen %q: unexpected update=%v", tc.visible, changed)
		}
	}
}

type ownershipHost struct {
	TerminalHost
	created   *host.Created
	closeWait chan struct{}
	closing   chan struct{}
}

func (h *ownershipHost) CreateSpace(_ context.Context, _, _ string) (*host.Created, error) {
	return h.created, nil
}

func (h *ownershipHost) Run(_ context.Context, _ host.PaneRef, _ string) error {
	return context.Canceled
}

func (h *ownershipHost) Close(_ context.Context, _ host.PaneRef, _, _ string) error {
	close(h.closing)
	<-h.closeWait
	return nil
}

func TestDomainTracksTemporarySpaceOwnershipAndClassification(t *testing.T) {
	t.Parallel()
	if !runnerSupported {
		t.Skip("interactive tty runner not supported on this platform")
	}
	closeWait := make(chan struct{})
	closing := make(chan struct{})
	th := &ownershipHost{
		created:   &host.Created{Pane: host.PaneRef{Kind: host.Herdr, ID: "w-tmp:p1"}, SpaceID: "w-tmp", SlotID: "w-tmp:t1"},
		closeWait: closeWait,
		closing:   closing,
	}
	d := New(Dependencies{TerminalHost: th, Executable: "/usr/bin/env"})
	done := make(chan error, 1)
	go func() {
		_, err := d.Run(t.Context(), Request{SessionID: "sess-1", Cwd: t.TempDir(), Command: "echo"})
		done <- err
	}()
	select {
	case <-closing:
	case err := <-done:
		t.Fatalf("terminal exited before closing its space: %v", err)
	}
	if !d.OwnsSpace("w-tmp") {
		t.Fatal("domain must own the temporary space until Close finishes")
	}
	// Structured ownership catches the temporary space even if its label was renamed to match a project folder.
	if !IsTemporarySpace(host.Space{ID: "w-tmp", Label: "project"}, d.OwnsSpace) {
		t.Fatal("owned temporary space was not classified as temporary")
	}
	close(closeWait)
	<-done
	if d.OwnsSpace("w-tmp") {
		t.Fatal("domain still owns the temporary space after Close finished")
	}

	for _, tc := range []struct {
		name  string
		space host.Space
		want  bool
	}{
		{"structured kind", host.Space{ID: "w1", Label: "project", WorkspaceKind: SpaceKind}, true},
		{"legacy label prefix", host.Space{ID: "w2", Label: SpaceLabelPrefix + "shell"}, true},
		{"named session legacy label", host.Space{ID: "s1:w3", Label: "work · " + SpaceLabelPrefix + "shell"}, true},
		{"legacy display name", host.Space{ID: "w4", DisplayName: SpaceLabelPrefix + "cli"}, true},
		{"normal project workspace", host.Space{ID: "w5", Label: "project"}, false},
	} {
		if got := IsTemporarySpace(tc.space, nil); got != tc.want {
			t.Errorf("%s: IsTemporarySpace(%+v) = %v, want %v", tc.name, tc.space, got, tc.want)
		}
	}
}
