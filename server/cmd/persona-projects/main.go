// Command persona-projects runs the independent team document service or manages project membership.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/teamdocs"
)

const usage = `Usage:
  persona-projects serve [-listen 127.0.0.1:18082]
  persona-projects grant PROJECT MEMBER reader|writer|approver
  persona-projects revoke PROJECT MEMBER

Set TEAM_PROJECT_DATABASE_PATH to an absolute path to a dedicated SQLite file.
Serve binds a literal loopback IP. For remote clients, place a TLS reverse proxy in front of it.
Grant writes a new project bearer to stdout and replaces any previous bearer for that member.
Revoke removes the member's access to the project.`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	if args[0] == "help" || args[0] == "-h" || args[0] == "--help" || len(args) == 2 && (args[1] == "--help" || args[1] == "-h") {
		fmt.Println(usage)
		return nil
	}
	var listenAddr netip.AddrPort
	switch args[0] {
	case "serve":
		f := flag.NewFlagSet("serve", flag.ContinueOnError)
		f.SetOutput(io.Discard)
		address := f.String("listen", "127.0.0.1:18082", "literal loopback IP and port")
		if err := f.Parse(args[1:]); err != nil || f.NArg() != 0 {
			return errors.New(usage)
		}
		var err error
		listenAddr, err = netip.ParseAddrPort(*address)
		if err != nil || !listenAddr.Addr().IsLoopback() {
			return errors.New("listen must be a literal loopback IP and port")
		}
	case "grant":
		if len(args) != 4 || (args[3] != "reader" && args[3] != "writer" && args[3] != "approver") {
			return errors.New(usage)
		}
	case "revoke":
		if len(args) != 3 {
			return errors.New(usage)
		}
	default:
		return errors.New(usage)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	setup, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	path, err := teamDatabase(os.Getenv("TEAM_PROJECT_DATABASE_PATH"))
	if err != nil {
		return err
	}
	database, err := db.OpenStandalone(setup, path)
	if err != nil {
		return errors.New("cannot open the team database")
	}
	defer database.Close()
	store := &teamdocs.Store{DB: database}
	if err := store.Init(setup); err != nil {
		return errors.New("cannot initialize the team database")
	}
	switch args[0] {
	case "grant":
		token, err := store.Grant(setup, args[1], args[2], args[3])
		if err != nil {
			return memberError(err)
		}
		_, err = fmt.Fprintln(os.Stdout, token)
		return err
	case "revoke":
		return memberError(store.Revoke(setup, args[1], args[2]))
	}
	cancel()
	ln, err := osproc.Listen("tcp", listenAddr.String())
	if err != nil {
		return errors.New("cannot listen on the requested loopback address")
	}
	fmt.Fprintln(os.Stderr, "Listening on", ln.Addr())
	srv := &http.Server{Handler: teamdocs.Handler(store), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case <-done:
		return errors.New("project HTTP listener stopped unexpectedly")
	case <-ctx.Done():
		drain, end := context.WithTimeout(context.Background(), 10*time.Second)
		defer end()
		if err := srv.Shutdown(drain); err != nil {
			_ = srv.Close()
			return errors.New("project HTTP shutdown timed out")
		}
		return nil
	}
}

func teamDatabase(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("set TEAM_PROJECT_DATABASE_PATH to an absolute SQLite file path")
	}
	return filepath.Clean(path), nil
}

func memberError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, teamdocs.ErrInvalid):
		return errors.New("invalid project, member or role")
	case errors.Is(err, teamdocs.ErrNotFound):
		return errors.New("membership not found")
	default:
		return errors.New("membership update failed")
	}
}
