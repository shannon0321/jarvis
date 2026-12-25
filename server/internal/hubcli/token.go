package hubcli

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/clitext"
	"github.com/shannon0321/jarvis/server/internal/extwire"
	"github.com/shannon0321/jarvis/server/internal/hub"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

const deviceTokensPath = "/api/v1/auth/tokens"

type issuedToken struct {
	ID     string   `json:"id"`
	Token  string   `json:"token"`
	Name   string   `json:"name"`
	Role   string   `json:"role"`
	Scopes []string `json:"scopes"`
}

func tokenCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	lang := i18n.Terminal()
	usage := i18n.T(lang, "hub-cli.token_usage", i18n.Args{"command": commandName() + " " + Word + "token create"})
	if len(args) == 1 && clitext.IsHelpArg(args[0]) {
		_, err := fmt.Fprintln(stdout, usage)
		return err
	}
	if len(args) == 0 || args[0] != "create" {
		return usageError(usage)
	}
	flags := flag.NewFlagSet(Word+"token create", flag.ContinueOnError)
	flags.SetOutput(stderr)
	name := flags.String("name", "", i18n.T(lang, "hub-cli.token_flag_name"))
	path := flags.String("out-file", "", i18n.T(lang, "hub-cli.token_flag_file"))
	var scopes []string
	flags.Func("scope", i18n.T(lang, "hub-cli.token_flag_scope"), func(scope string) error {
		scopes = append(scopes, scope)
		return nil
	})
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return usageError(usage)
	}
	label := strings.TrimSpace(*name)
	if flags.NArg() != 0 || label == "" || utf8.RuneCountInString(label) > 80 || *path == "" || !extwire.ValidDeviceScopes(scopes) {
		return usageError(usage)
	}
	if _, err := os.Lstat(*path); !os.IsNotExist(err) {
		if err != nil {
			return err
		}
		return errors.New(i18n.T(lang, "hub-cli.token_file_exists"))
	}
	file, err := os.CreateTemp(filepath.Dir(*path), filepath.Base(*path)+".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err := file.Chmod(0600); err != nil {
		return err
	}

	// The endpoint returns the only cleartext copy; keep failures and terminal output free of response bodies.
	body, err := json.Marshal(map[string]any{"name": label, "kind": "other", "scopes": scopes})
	if err != nil {
		return err
	}
	res, err := hub.LocalAdminRequest(ctx, http.MethodPost, deviceTokensPath, bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return errors.New(i18n.T(lang, "hub-cli.token_issue_failed", i18n.Args{"status": res.StatusCode}))
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 16<<10))
	if err != nil {
		return errors.New(i18n.T(lang, "hub-cli.token_bad_response"))
	}
	var cred issuedToken
	decodeErr := json.Unmarshal(raw, &cred)
	id, _ := strings.CutPrefix(cred.ID, "dev_")
	_, idErr := hex.DecodeString(id)
	if idErr != nil || id == cred.ID || len(id) != 12 {
		return errors.New(i18n.T(lang, "hub-cli.token_bad_response"))
	}
	if decodeErr != nil || cred.Role != "scoped" || cred.Token == "" ||
		!slices.Equal(slices.Sorted(slices.Values(scopes)), slices.Sorted(slices.Values(cred.Scopes))) {
		return discardToken(ctx, cred.ID, errors.New(i18n.T(lang, "hub-cli.token_bad_response")), lang)
	}
	if err := saveToken(file, *path, cred); err != nil {
		return discardToken(ctx, cred.ID, err, lang)
	}
	_, err = fmt.Fprintln(stdout, i18n.T(lang, "hub-cli.token_saved", i18n.Args{"id": cred.ID, "scopes": strings.Join(cred.Scopes, ", ")}))
	return err
}

func saveToken(file *os.File, path string, cred issuedToken) error {
	if err := json.NewEncoder(file).Encode(cred); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	// Publish the complete file atomically. A concurrent writer or symlink can only win the name, never get replaced.
	if err := os.Link(file.Name(), path); err != nil {
		return err
	}
	if dir, err := os.Open(filepath.Dir(path)); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

func discardToken(ctx context.Context, id string, cause error, lang i18n.Lang) error {
	res, err := hub.LocalAdminRequest(context.WithoutCancel(ctx), http.MethodDelete, deviceTokensPath+"/"+id, nil)
	if err == nil {
		_ = res.Body.Close()
		if res.StatusCode == http.StatusOK || res.StatusCode == http.StatusNotFound {
			return cause
		}
	}
	return fmt.Errorf("%w: %s", cause, i18n.T(lang, "hub-cli.token_revoke_failed", i18n.Args{"id": id}))
}
