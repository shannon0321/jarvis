package backup

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/clitext"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

const Usage = `personad backup create [--output <file>] [--retain <number>] [--database-dir <dir>]
                           snapshot both online SQLite databases and publish a verified mode-0600 bundle
  personad backup inspect --bundle <file> [--json]
                           check bundle integrity offline and print a summary
  personad backup verify --bundle <file>
                           verify file checksums, SQLite integrity and encryption-key identity
  personad backup restore --bundle <file> --writes-quiesced [--database-dir <dir>]
                           stage both databases and runtime files, preserve previous state, and roll back on failure

  Put create's --output outside the runtime's managers/assistant, extensions, skills,
  hub.machines_kept and tls directories: they are collected, so create refuses it.
  The default destination is the runtime's backups/sqlite directory, keeping the seven newest SQLite backups.`

type operatorRunner interface {
	Create(context.Context, Options) (Result, error)
	Verify(context.Context, Options) (Result, error)
	Restore(context.Context, Options) (Result, error)
}

// Run is the top-level personad backup command.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) > 0 {
		switch args[0] {
		case "inspect":
			return runInspect(ctx, args[1:], stdout)
		case "sqlite":
			return runSQLiteSnapshot(ctx, args[1:], stderr)
		}
	}
	return runWithOperator(ctx, NewOperator(), args, stdout, stderr)
}

func operationSecrets(opts Options) []string {
	secrets := []string{identity.Getenv("PERSONA_DATABASE_URL")}
	for _, name := range []string{filepath.Join(opts.Home, "hub.json"), filepath.Join(opts.Home, "managers", "assistant", "manager.json")} {
		raw, err := os.ReadFile(name)
		if err != nil {
			continue
		}
		var value any
		if json.Unmarshal(raw, &value) == nil {
			collectSensitiveStrings(value, "", &secrets)
		}
	}
	for _, secret := range secrets {
		if u, err := url.Parse(secret); err == nil && (u.Scheme == "postgres" || u.Scheme == "postgresql") {
			password, _ := u.User.Password()
			secrets = append(secrets, password, u.Query().Get("password"), u.Query().Get("sslpassword"))
		}
	}
	return secrets
}

func collectSensitiveStrings(value any, key string, out *[]string) {
	switch value := value.(type) {
	case map[string]any:
		for childKey, child := range value {
			collectSensitiveStrings(child, childKey, out)
		}
	case []any:
		for _, child := range value {
			collectSensitiveStrings(child, key, out)
		}
	case string:
		normalized := strings.ToLower(strings.ReplaceAll(key, "-", "_"))
		if normalized == "key" || normalized == "database_url" || normalized == "tailcat_addr" ||
			strings.Contains(normalized, "token") || strings.Contains(normalized, "secret") ||
			strings.Contains(normalized, "password") || strings.Contains(normalized, "api_key") ||
			strings.Contains(normalized, "apikey") || strings.Contains(normalized, "credential") {
			*out = append(*out, value)
		}
	}
}

func runWithOperator(ctx context.Context, operator operatorRunner, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return clitext.UsageError("usage: " + Usage)
	}
	command := args[0]
	if command != "create" && command != "verify" && command != "restore" {
		return clitext.UsageError("unknown backup command " + fmt.Sprintf("%q", command) + "\nusage: " + Usage)
	}
	flags := flag.NewFlagSet("personad backup "+command, flag.ContinueOnError)
	flags.SetOutput(stderr)
	opts := Options{}
	flags.StringVar(&opts.Home, "home", identity.HomeDir(), "Persona runtime directory")
	flags.StringVar(&opts.DatabaseDir, "database-dir", "", "override the SQLite database directory")
	if command == "create" || command == "restore" {
		flags.BoolVar(&opts.WritesQuiesced, "writes-quiesced", false, "confirm the hub and built-in manager are stopped")
	}
	if command == "create" {
		flags.StringVar(&opts.Output, "output", "", "new bundle path; defaults to the managed backup directory")
		flags.IntVar(&opts.Retain, "retain", defaultRetention, "SQLite backups to keep in the default directory")
	} else {
		flags.StringVar(&opts.Bundle, "bundle", "", "bundle to read")
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return clitext.UsageError("usage: personad backup " + command + " [options]")
	}
	var result Result
	var err error
	switch command {
	case "create":
		result, err = operator.Create(ctx, opts)
	case "verify":
		result, err = operator.Verify(ctx, opts)
	case "restore":
		result, err = operator.Restore(ctx, opts)
	}
	if err != nil {
		return errors.New(redact(err.Error(), operationSecrets(opts)...))
	}
	printResult(stdout, command, result)
	return nil
}

func printResult(stdout io.Writer, command string, result Result) {
	switch {
	case result.Restored:
		fmt.Fprintf(stdout, "restored and verified %s\n", result.Bundle)
		if result.PreviousHubDB != "" {
			fmt.Fprintf(stdout, "previous hub database preserved as %s\n", result.PreviousHubDB)
		}
		if result.PreviousManagerDB != "" {
			fmt.Fprintf(stdout, "previous built-in manager database preserved as %s\n", result.PreviousManagerDB)
		}
		if result.PreviousFiles != "" {
			fmt.Fprintf(stdout, "previous runtime files preserved in %s\n", result.PreviousFiles)
		}
		if result.KeptDockerPassword {
			fmt.Fprintln(stdout, "kept this install's docker/db-password: the bundle's copy belongs to the database cluster it was taken from, not to this one")
		}
	case result.Verified && command == "create":
		fmt.Fprintf(stdout, "created and verified %s\n", result.Bundle)
	default:
		fmt.Fprintf(stdout, "verified %s\n", result.Bundle)
	}
	for _, note := range result.Notes {
		fmt.Fprintln(stdout, note)
	}
}

func runSQLiteSnapshot(ctx context.Context, args []string, stderr io.Writer) error {
	flags := flag.NewFlagSet("personad backup sqlite", flag.ContinueOnError)
	flags.SetOutput(stderr)
	source := flags.String("source", "", "existing SQLite database")
	output := flags.String("output", "", "new zstd snapshot")
	part := flags.String("part", "", "hub or manager")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *source == "" || *output == "" || flags.NArg() != 0 {
		return clitext.UsageError("usage: personad backup sqlite --source <path> --output <path> --part <hub|manager>")
	}
	return createSQLiteSnapshot(ctx, *source, *output, *part)
}

var postgresURLPattern = lazyre.New(`(?i)postgres(?:ql)?://[^\s"'<>]+`)
var passwordPattern = lazyre.New(`(?i)(password|sslpassword|PGPASSWORD|PGSSLPASSWORD)=[^\s"'<>]+`)

func redact(text string, secrets ...string) string {
	for _, secret := range secrets {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "<redacted>")
		}
	}
	text = postgresURLPattern.ReplaceAllString(text, "<redacted-database-url>")
	return passwordPattern.ReplaceAllString(text, "$1=<redacted>")
}
