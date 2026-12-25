package agyruntime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

type diskMetadata struct {
	IsInternal   bool         `json:"is_internal"`
	Archived     bool         `json:"archived"`
	Deleted      bool         `json:"deleted"`
	LastModified string       `json:"last_modified_time"`
	LastInput    string       `json:"-"`
	Summary      *diskSummary `json:"summary"`
}

type diskSummary struct {
	Title                string   `json:"Title"`
	Steps                int      `json:"NumSteps"`
	UpdatedAt            string   `json:"UpdatedAt"`
	WorkspaceURIs        []string `json:"WorkspaceURIs"`
	AgentName            string   `json:"AgentName"`
	ParentConversationID string   `json:"ParentConversationID"`
	Archived             bool     `json:"Archived"`
	Deleted              bool     `json:"Deleted"`
}

type summaryRecord struct {
	ID         string `json:"conversation_id"`
	Title      string `json:"title"`
	Steps      int    `json:"step_count"`
	Workspaces string `json:"workspace_uris"`
	Updated    string `json:"last_modified_time"`
	Input      string `json:"last_user_input_time"`
	Agent      string `json:"agent_name"`
	Parent     string `json:"parent_conversation_id"`
	Status     string `json:"status"`
	Archived   int    `json:"archived"`
	Deleted    int    `json:"deleted"`
	Internal   int    `json:"is_internal"`
}

func (r *Runtime) diskCatalog(ctx context.Context) (map[string]diskMetadata, error) {
	data := r.cfg.Data
	cache, cacheErr := readCatalogCache(data)
	db := filepath.Join(data, "conversation_summaries.db")
	if _, err := os.Stat(db); errors.Is(err, os.ErrNotExist) {
		return cache, cacheErr
	} else if err != nil {
		return nil, err
	}
	if r.cfg.QuerySQLite == nil {
		return nil, errors.New("Antigravity summary catalog reader is unavailable")
	}
	records, err := r.summaryRecords(ctx, db)
	if err != nil {
		return nil, err
	}
	return catalogFromSummaries(records, cache), nil
}

func readCatalogCache(data string) (map[string]diskMetadata, error) {
	var file struct {
		Conversations map[string]diskMetadata `json:"conversations"`
	}
	raw, err := readMetadata(filepath.Join(data, "cache", "conversation_metadata.json"))
	if err != nil {
		return nil, err
	}
	err = json.Unmarshal(raw, &file)
	if err == nil && file.Conversations == nil {
		err = errors.New("Antigravity conversation catalog has no conversation map")
	}
	return file.Conversations, err
}

func (r *Runtime) summaryRecords(ctx context.Context, db string) ([]summaryRecord, error) {
	var fields []struct{ Name string }
	if err := r.cfg.QuerySQLite(ctx, db, "SELECT name FROM pragma_table_info('conversation_summaries')", &fields); err != nil {
		return nil, err
	}
	names := make(map[string]bool, len(fields))
	for _, field := range fields {
		names[field.Name] = true
	}
	columns := []string{"conversation_id", "title", "step_count", "workspace_uris", "last_modified_time"}
	for _, column := range []string{"last_user_input_time", "agent_name", "parent_conversation_id", "status", "archived", "deleted", "is_internal"} {
		if names[column] {
			columns = append(columns, column)
		}
	}
	var rows []summaryRecord
	err := r.cfg.QuerySQLite(ctx, db, "SELECT "+strings.Join(columns, ", ")+" FROM conversation_summaries", &rows)
	return rows, err
}

func catalogFromSummaries(records []summaryRecord, cache map[string]diskMetadata) map[string]diskMetadata {
	catalog := make(map[string]diskMetadata, len(records))
	for _, s := range records {
		meta := cache[s.ID]
		summary := diskSummary{}
		if meta.Summary != nil {
			summary = *meta.Summary
		}
		// SQLite membership and workspace data are authoritative when present.
		summary.WorkspaceURIs = nil
		_ = json.Unmarshal([]byte(s.Workspaces), &summary.WorkspaceURIs)
		summary.Title, summary.Steps, summary.UpdatedAt = s.Title, s.Steps, s.Updated
		if s.Agent != "" {
			summary.AgentName = s.Agent
		}
		if s.Parent != "" {
			summary.ParentConversationID = s.Parent
		}
		meta.Archived = meta.Archived || s.Archived != 0 || strings.HasSuffix(s.Status, "ARCHIVED")
		meta.Deleted = meta.Deleted || s.Deleted != 0 || strings.HasSuffix(s.Status, "DELETED")
		meta.IsInternal = meta.IsInternal || s.Internal != 0
		meta.LastInput, meta.Summary = s.Input, &summary
		catalog[s.ID] = meta
	}
	for id, meta := range cache {
		if _, exists := catalog[id]; !exists && nativeDeleted(meta) {
			catalog[id] = meta
		}
	}
	return catalog
}
