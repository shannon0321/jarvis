package legacyimport

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/shannon0321/jarvis/server/internal/managerconf"
)

func TestInstalledSourcesReuseHubConnectionForNamedManagerDatabase(t *testing.T) {
	t.Setenv("PERSONA_DATABASE_URL", "postgresql://owner:example-password@example.com/hub?sslmode=require")
	home := t.TempDir()
	writeConfig(t, filepath.Join(home, "hub.json"), `{"database_url":"postgresql://owner@old.example.com/old-hub"}`)
	writeConfig(t, managerconf.DefaultFile(home), `{"database_name":"manager"}`)

	src, err := SourcesFromHome(home)
	if err != nil {
		t.Fatal(err)
	}
	hub, err := pgx.ParseConfig(src.Hub)
	if err != nil {
		t.Fatal("hub connection settings could not be parsed")
	}
	manager, err := pgx.ParseConfig(src.Manager)
	if err != nil {
		t.Fatal("manager connection settings could not be parsed")
	}
	if hub.Database != "hub" || manager.Database != "manager" || hub.Host != manager.Host ||
		hub.User != manager.User || hub.Password != manager.Password || manager.TLSConfig == nil {
		t.Fatal("manager database did not retain the Hub connection options")
	}
}

func TestInstalledSourcesKeepDedicatedManagerConnection(t *testing.T) {
	t.Setenv("PERSONA_DATABASE_URL", "")
	home := t.TempDir()
	writeConfig(t, filepath.Join(home, "hub.json"), `{"database_url":"postgresql://hub@hub.example.com/hub"}`)
	writeConfig(t, managerconf.DefaultFile(home), `{"database_url":"postgresql://manager@manager.example.com/manager"}`)
	sources, err := SourcesFromHome(home)
	if err != nil {
		t.Fatal(err)
	}
	if sources.Manager != "postgresql://manager@manager.example.com/manager" {
		t.Fatal("manager connection was replaced by Hub connection settings")
	}
}

func TestConnectionErrorDoesNotExposeTheDSNOrPassword(t *testing.T) {
	const raw = "postgresql://owner:synthetic-secret@example.com/hub"
	cfg, err := pgx.ParseConfig(raw)
	if err != nil {
		t.Fatal("synthetic connection settings could not be parsed")
	}
	out := connectionError(cfg, errors.New(raw+": synthetic-secret: authentication failed")).Error()
	if strings.Contains(out, "synthetic-secret") || !strings.Contains(out, "authentication failed") {
		t.Fatal("diagnostic did not preserve only the safe error")
	}
}

func writeConfig(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}
