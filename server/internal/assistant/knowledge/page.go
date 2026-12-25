package knowledge

import (
	"errors"
	"net/http"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	engine "github.com/shannon0321/jarvis/server/internal/knowledge"
)

// categoryLabel resolves a user-facing label for a knowledge page, preferring an explicit domain display name and
// falling back to a localized label for the page's entity kind.
func categoryLabel(lang i18n.Lang, existing, kind string) string {
	if label := strings.TrimSpace(existing); label != "" {
		return label
	}
	switch strings.TrimSpace(kind) {
	case "person":
		return i18n.T(lang, "assistant-knowledge.kind_person")
	case "team":
		return i18n.T(lang, "assistant-knowledge.kind_team")
	case "project":
		return i18n.T(lang, "assistant-knowledge.kind_project")
	case "service":
		return i18n.T(lang, "assistant-knowledge.kind_service")
	case "repo":
		return i18n.T(lang, "assistant-knowledge.kind_repo")
	case "infra":
		return i18n.T(lang, "assistant-knowledge.kind_infra")
	case "tool":
		return i18n.T(lang, "assistant-knowledge.kind_tool")
	case "runbook":
		return i18n.T(lang, "assistant-knowledge.kind_runbook")
	case "incident":
		return i18n.T(lang, "assistant-knowledge.kind_incident")
	case "decision":
		return i18n.T(lang, "assistant-knowledge.kind_decision")
	case "qa":
		return i18n.T(lang, "assistant-knowledge.kind_qa")
	default:
		return i18n.T(lang, "assistant-knowledge.kind_memory")
	}
}

func (d *Domain) servePage(w http.ResponseWriter, r *http.Request) {
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	if ref == "" || strings.ContainsAny(ref, "/\\\x00") || strings.Contains(ref, "..") {
		apierr.WriteCode(w, http.StatusBadRequest, "knowledge_page_invalid", i18n.Err("assistant-knowledge.page_invalid"))
		return
	}
	if !d.store.Mounted() {
		apierr.WriteCode(w, http.StatusNotFound, "knowledge_page_not_found", i18n.Err("assistant-knowledge.page_not_found"))
		return
	}
	page, err := d.store.PageView(r.Context(), ref)
	switch {
	case errors.Is(err, engine.ErrPageNotFound):
		apierr.WriteCode(w, http.StatusNotFound, "knowledge_page_not_found", i18n.Err("assistant-knowledge.page_not_found"))
		return
	case err != nil:
		apierr.WriteCode(w, http.StatusServiceUnavailable, "knowledge_store_unavailable", i18n.Err("assistant-knowledge.store_unavailable"))
		return
	}
	lang := i18n.FromRequest(r).Or(d.lang(r.Context()))
	page.Category = categoryLabel(lang, page.Category, page.Kind)
	apierr.WriteJSON(w, assistantwire.KnowledgePage(page))
}
