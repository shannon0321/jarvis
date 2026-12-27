package assistant

import (
	"context"
	"net/http"
	"testing"
)

func TestAgentsDisplayWriteRequiresFullAccessAndABoolean(t *testing.T) {
	s, _ := navigationService(t, newSettingsBoardStore())
	path := "/api/v1/agents/display-settings"
	if w := boardCall(s, "PUT", path, `{"use_herdr_tab_name":true}`, roleAnswer); w.Code != http.StatusForbidden {
		t.Fatal(w.Code)
	}
	for _, body := range []string{`{}`, `{"use_herdr_tab_name":"true"}`, `{"use_herdr_tab_name":null}`, `nope`} {
		if w := boardCall(s, "PUT", path, body, roleFull); w.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d", body, w.Code)
		}
	}
}

func TestAgentsDisplayHerdrNamePersistsAcrossServices(t *testing.T) {
	database := todoTestDB(t)
	a, _ := navigationService(t, database)
	b, _ := navigationService(t, database)
	ctx := context.Background()
	path := "/api/v1/agents/display-settings"
	if a.useHerdrTabName(ctx) || b.useHerdrTabName(ctx) {
		t.Fatal("herdr names should be opt-in")
	}
	if w := boardCall(a, "PUT", path, `{"use_herdr_tab_name":true}`, roleFull); w.Code != 200 {
		t.Fatalf("enable: %d %s", w.Code, w.Body)
	}
	if got, err := b.agentsDisplay.Read(ctx); err != nil || !got.UseHerdrTabName {
		t.Fatalf("saved opt-in: %+v %v", got, err)
	}
	if w := boardCall(b, "PUT", path, `{"use_herdr_tab_name":false}`, roleFull); w.Code != 200 {
		t.Fatalf("disable: %d %s", w.Code, w.Body)
	}
	if got, err := a.agentsDisplay.Read(ctx); err != nil || got.UseHerdrTabName {
		t.Fatalf("saved opt-out: %+v %v", got, err)
	}
}

func TestAgentsDisplayUnavailable(t *testing.T) {
	s, _ := navigationService(t, nil)
	for _, method := range []string{"GET", "PUT"} {
		w := boardCall(s, method, "/api/v1/agents/display-settings", `{"use_herdr_tab_name":false}`, roleFull)
		if w.Code != 503 {
			t.Fatal(w.Code)
		}
	}
}
