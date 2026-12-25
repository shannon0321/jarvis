// persona-migrate-sqlite stages and verifies a snapshot of both PostgreSQL stores.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/shannon0321/jarvis/server/internal/db/legacyimport"
	"github.com/shannon0321/jarvis/server/internal/identity"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "persona-migrate-sqlite:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	output := flag.String("output-dir", "", "Directory for hub.sqlite and manager.sqlite")
	verify := flag.Bool("verify-only", false, "Compare the existing SQLite pair with PostgreSQL without copying")
	quiescent := flag.Bool("require-quiescent", false, "Require no other PostgreSQL client connections or prepared transactions")
	fromHome := flag.Bool("from-persona-home", false, "Resolve legacy credentials from the installed Persona configuration")
	hubEnv := flag.String("hub-dsn-env", "", "Environment variable containing hub PostgreSQL connection settings")
	managerEnv := flag.String("manager-dsn-env", "", "Environment variable containing manager PostgreSQL connection settings")
	flag.Parse()
	if *output == "" || flag.NArg() != 0 {
		flag.Usage()
		return errors.New("specify an output directory")
	}
	sources, err := sourceConfig(*fromHome, *hubEnv, *managerEnv)
	if err != nil {
		return err
	}
	report, err := legacyimport.Run(ctx, sources, legacyimport.Options{
		OutputDir: *output, VerifyOnly: *verify, RequireQuiescent: *quiescent,
	})
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(report)
}

func sourceConfig(fromHome bool, hubEnv, managerEnv string) (legacyimport.Sources, error) {
	if fromHome {
		if hubEnv != "" || managerEnv != "" {
			return legacyimport.Sources{}, errors.New("--from-persona-home cannot be combined with connection environment options")
		}
		return legacyimport.SourcesFromHome(identity.HomeDir())
	}
	hub, err := dsn(hubEnv)
	if err != nil {
		return legacyimport.Sources{}, err
	}
	manager, err := dsn(managerEnv)
	return legacyimport.Sources{Hub: hub, Manager: manager}, err
}

func dsn(name string) (string, error) {
	if name == "" {
		return "", nil
	}
	v, ok := os.LookupEnv(name)
	if !ok || v == "" {
		return "", fmt.Errorf("connection environment variable %q is empty or unset", name)
	}
	return v, nil
}
