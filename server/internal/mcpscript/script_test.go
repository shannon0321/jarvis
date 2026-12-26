//go:build linux || darwin

package mcpscript

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/shannon0321/jarvis/server/internal/mcpclient"
)

const validCatalog = `{"tools":[{"name":"read-item","inputSchema":{"type":"object"}}]}`

func TestScriptPreviewMarksTruncation(t *testing.T) {
	firstForty := "#!/bin/sh\n" + strings.Repeat("# visible\n", 38) + "# line 40"
	longPrefix := "#!/bin/sh\n# x"
	for _, tc := range []struct{ name, source, want string }{
		{"exactly forty lines", firstForty, firstForty},
		{"trailing newline", firstForty + "\n", firstForty},
		{"line limit", firstForty + "\n# line 41\n", firstForty + "\n…"},
		{"byte limit", longPrefix + strings.Repeat("é", 2100), longPrefix + strings.Repeat("é", 2039) + "\n…"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "sample.sh")
			if err := os.WriteFile(path, []byte(tc.source), 0700); err != nil {
				t.Fatal(err)
			}
			info, err := Inspect(path)
			if err != nil {
				t.Fatal(err)
			}
			if info.Preview != tc.want {
				t.Errorf("preview length %d, marker line %t; want %d, %t",
					len(info.Preview), strings.HasSuffix(info.Preview, "\n…"), len(tc.want), strings.HasSuffix(tc.want, "\n…"))
			}
		})
	}
}

func TestScriptCheckAndTamperRefusal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sample.sh")
	approved := []byte("#!/bin/sh\n# approved sample\n")
	if err := os.WriteFile(path, approved, 0700); err != nil {
		t.Fatal(err)
	}
	info, err := Inspect(path)
	if err != nil || info.Path != path || !strings.Contains(info.Preview, "approved sample") {
		t.Fatalf("inspect: %+v %v", info, err)
	}
	for _, tc := range []struct {
		name, catalog string
	}{
		{"valid", validCatalog},
		{"schema", `{"tools":[{"name":"sample","inputSchema":{"type":"object","required":false}}]}`},
		{"name", `{"tools":[{"name":"--describe","inputSchema":{"type":"object"}}]}`},
		{"duplicate", `{"tools":[{"name":"a","inputSchema":{"type":"object"}},{"name":"a","inputSchema":{"type":"object"}}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			args := []string{"--check", "--expect-sha256", info.SHA256, "--", path, "sample-arg"}
			err := runCLI(t.Context(), args, nil, &out, io.Discard,
				func(s script, ctx context.Context, args []string, _ []byte, limit int) ([]byte, []byte, error) {
					if !bytes.Equal(s.bytes, approved) || !slices.Equal(args, []string{"--describe", "sample-arg"}) || limit != maxDescribe {
						t.Fatalf("unexpected discovery launch: %v %d", args, limit)
					}
					if _, ok := ctx.Deadline(); !ok {
						t.Fatal("discovery has no deadline")
					}
					return []byte(tc.catalog), nil, nil
				})
			if (err == nil) != (tc.name == "valid") || (out.String() == "ok\n") != (tc.name == "valid") {
				t.Fatalf("check: %q %v", out.String(), err)
			}
		})
	}
	snapshot, _, err := readScript(path, info.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n# different sample\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(snapshot.bytes, approved) {
		t.Fatal("open script snapshot changed")
	}
	err = runCLI(t.Context(), []string{"--check", "--expect-sha256", info.SHA256, "--", path}, nil, io.Discard, io.Discard,
		func(script, context.Context, []string, []byte, int) ([]byte, []byte, error) {
			t.Fatal("modified script ran")
			return nil, nil, nil
		})
	if !errors.Is(err, ErrModified) {
		t.Fatalf("changed file: %v", err)
	}
	if err := runCLI(t.Context(), []string{"--expect-sha256", "", "--", path}, nil, io.Discard, io.Discard, nil); err == nil {
		t.Fatal("accepted an explicitly empty digest")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Inspect(path); err == nil {
		t.Fatal("accepted a non-executable script")
	}
}

type stdio struct {
	*io.PipeReader
	*io.PipeWriter
}

func (s stdio) Close() error {
	return errors.Join(s.PipeReader.Close(), s.PipeWriter.Close())
}

func TestScriptMCPDiscoveryCallAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		serverRead, clientWrite := io.Pipe()
		clientRead, serverWrite := io.Pipe()
		client := mcpclient.NewStdio(stdio{clientRead, clientWrite})
		done := make(chan error, 1)
		cut := make(chan struct{})
		entered := make(chan struct{})
		exec := func(ctx context.Context, op string, args json.RawMessage, _ int) ([]byte, []byte, error) {
			switch op {
			case "--describe":
				return []byte(validCatalog), nil, nil
			case "read-item":
				switch string(args) {
				case `{"case":"block"}`:
					close(entered)
					<-ctx.Done()
					close(cut)
					return nil, nil, ctx.Err()
				case `{"case":"text"}`:
					return []byte(`{"text":"script result"}`), nil, nil
				case `{"case":"content"}`:
					return []byte(`{"content":[{"type":"text","text":"script result"}],"isError":true}`), nil, nil
				default:
					return []byte(" script result \n"), nil, nil
				}
			}
			return nil, nil, errors.New("unexpected operation")
		}
		tools, err := describe(t.Context(), exec)
		if err != nil {
			t.Fatal(err)
		}
		go func() { done <- serve(t.Context(), serverRead, serverWrite, tools, exec) }()
		defer func() {
			_ = client.Close()
			if err := <-done; err != nil {
				t.Error(err)
			}
			_ = serverWrite.Close()
		}()
		if _, err := client.Initialize(t.Context(), mcpclient.Implementation{Name: "demo", Version: "1"}); err != nil {
			t.Fatal(err)
		}
		got, err := client.ListTools(t.Context())
		if err != nil || len(got) != 1 || got[0].Name != "read-item" {
			t.Fatalf("discovery: %+v %v", got, err)
		}
		for _, tc := range []string{"text", "raw", "content"} {
			got, err := client.CallTool(t.Context(), "read-item", json.RawMessage(`{"case":"`+tc+`"}`), nil)
			if err != nil || len(got.Content) != 1 || got.IsError != (tc == "content") || !bytes.Contains(got.Content[0], []byte("script result")) {
				t.Fatalf("%s: %+v %v", tc, got, err)
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		callDone := make(chan error, 1)
		go func() {
			_, err := client.CallTool(ctx, "read-item", json.RawMessage(`{"case":"block"}`), nil)
			callDone <- err
		}()
		<-entered
		cancel()
		<-cut
		if err := <-callDone; !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel: %v", err)
		}
	})
}
