package legacyimport

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/managerconf"
)

// SourcesFromHome resolves the same local database credentials as the legacy
// services. It reads only the two configuration files and keeps DSNs in memory.
func SourcesFromHome(home string) (Sources, error) {
	var hub struct {
		URL       string `json:"database_url"`
		Assistant struct {
			External bool `json:"external"`
		} `json:"assistant"`
	}
	if err := loadConfig(filepath.Join(home, "hub.json"), &hub); err != nil {
		return Sources{}, errors.New("cannot read the legacy Hub configuration")
	}
	if hub.Assistant.External {
		return Sources{}, errors.New("the built-in Manager is configured on another host")
	}
	if override := identity.Getenv("PERSONA_DATABASE_URL"); override != "" {
		hub.URL = override
	}
	hubURL, err := postgresURL(hub.URL)
	if err != nil {
		return Sources{}, errors.New("the Hub configuration must name its legacy PostgreSQL database")
	}
	var own managerconf.OwnDatabase
	if err := loadConfig(managerconf.DefaultFile(home), &own); err != nil {
		return Sources{}, errors.New("cannot read the legacy Manager configuration")
	}
	switch {
	case own.Name != "":
		q := hubURL.Query()
		q.Del("dbname")
		hubURL.RawQuery = q.Encode()
		hubURL.Path, hubURL.RawPath = "/"+own.Name, ""
		return Sources{Hub: hub.URL, Manager: hubURL.String()}, nil
	case own.URL != "":
		if _, err := postgresURL(own.URL); err != nil {
			return Sources{}, errors.New("the Manager configuration must name its legacy PostgreSQL database")
		}
		return Sources{Hub: hub.URL, Manager: own.URL}, nil
	default:
		return Sources{}, errors.New("the legacy Manager configuration names no database of its own")
	}
}

func loadConfig(path string, config any) error {
	raw, err := managerconf.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, config)
}

func postgresURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || (len(u.Path) <= 1 && u.Query().Get("dbname") == "") {
		return nil, errors.New("invalid PostgreSQL database URL")
	}
	return u, nil
}

func connectionError(cfg *pgx.ConnConfig, err error) error {
	message := err.Error()
	for _, secret := range []string{cfg.ConnString(), cfg.Password} {
		if secret != "" {
			message = strings.ReplaceAll(message, secret, "[redacted]")
		}
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return fmt.Errorf("PostgreSQL connection rejected: %s", message)
	}
	return fmt.Errorf("PostgreSQL connection failed: %s", message)
}

// redactPostgresError keeps the phase and SQLSTATE while dropping server text
// that may describe a source row. Connection diagnostics are redacted separately.
func redactPostgresError(err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return err
	}
	message := "PostgreSQL error (SQLSTATE " + pgErr.Code + ")"
	return errors.New(strings.ReplaceAll(err.Error(), pgErr.Error(), message))
}
