package ttyexec

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/nodeclient"
)

func TestCLIWaitsForTheTerminalAndReturnsTheCommandsStatus(t *testing.T) {
	t.Setenv("PERSONA_SESSION_TOOL_TICKET", "fixture-ticket")
	t.Setenv("PERSONA_SESSION_ID", "example-session")
	t.Setenv("CODEX_THREAD_ID", "example-thread")

	for _, tc := range []struct {
		name string
		code int
	}{
		{"success", 0},
		{"command_failed", 47},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, server := net.Pipe()
			defer server.Close()
			got := make(chan int, 1)
			var out, errOut bytes.Buffer
			go func() {
				got <- run(t.Context(), []string{"--title", "Authentication", "--hint", "Password:", "--", "/bin/sh", "-c", "example"}, func(ctx context.Context, req any) ([]byte, error) {
					defer client.Close()
					defer context.AfterFunc(ctx, func() { client.Close() })()
					if err := json.NewEncoder(client).Encode(req); err != nil {
						return nil, err
					}
					return bufio.NewReader(client).ReadBytes('\n')
				}, &out, &errOut)
			}()

			var wire nodeclient.Request
			if err := json.NewDecoder(server).Decode(&wire); err != nil {
				t.Fatal(err)
			}
			var req Request
			if err := json.Unmarshal(wire.Input, &req); err != nil {
				t.Fatal(err)
			}
			if wire.Kind != Method || wire.SessionID != "example-session" || wire.SessionToolTicket != "fixture-ticket" ||
				wire.CodexThreadID != "example-thread" || req.Command != "/bin/sh" || strings.Join(req.Args, " ") != "-c example" ||
				!filepath.IsAbs(req.Cwd) || req.Title != "Authentication" || req.PromptHint != "Password:" {
				t.Fatalf("incorrect request: %+v, %+v", wire, req)
			}
			select {
			case <-got:
				t.Fatal("tty-exec returned while the command was still waiting")
			default:
			}

			reply := Reply{Result: &Result{ExitCode: tc.code, Output: "post-auth output\n"}}
			if err := json.NewEncoder(server).Encode(reply); err != nil {
				t.Fatal(err)
			}
			if code := <-got; code != tc.code || out.String() != reply.Result.Output || errOut.Len() != 0 {
				t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, out.String(), errOut.String())
			}
		})
	}
}

func TestCLIParsesShellWithoutRewritingTheScript(t *testing.T) {
	t.Parallel()
	script := "printf '%s\\n' \"$HOME\" && test -t 0"
	req, err := parse([]string{"--shell", script}, io.Discard)
	if err != nil || req.Command != "/bin/sh" || len(req.Args) != 2 || req.Args[0] != "-c" || req.Args[1] != script {
		t.Fatalf("request = %+v, error = %v", req, err)
	}
	if _, err := parse([]string{"--shell", script, "--", "echo"}, io.Discard); err == nil {
		t.Fatal("accepted both a script and a direct command")
	}
}

func TestCLIReportsNodeRefusalAndMissingResult(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		line string
		want string
	}{
		{`{"error":"interactive command is unavailable"}`, "unavailable"},
		{`{"ok":true}`, "invalid result"},
		{`{"result":{"exit_code":276}}`, "invalid result"},
	} {
		var stderr bytes.Buffer
		code := run(t.Context(), []string{"--", "echo"}, func(context.Context, any) ([]byte, error) {
			return []byte(tc.line), nil
		}, io.Discard, &stderr)
		if code != 125 || !strings.Contains(stderr.String(), tc.want) {
			t.Errorf("exit = %d, stderr = %q", code, stderr.String())
		}
	}
}
