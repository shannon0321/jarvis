package catalogsrc

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/modelhttp"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func (r Reader) httpModels(ctx context.Context, source modelcatalog.Source, setting *proto.CatalogPolicy) ([]proto.AgentModel, error) {
	env := r.deps.Env
	if source.EnableEnv != "" && !slices.Contains([]string{"1", "true", "yes", "on"}, strings.ToLower(strings.TrimSpace(env[source.EnableEnv]))) {
		return nil, nil
	}
	base := cmp.Or(source.BaseURL, env[source.BaseURLEnv])
	if base == "" {
		return nil, fmt.Errorf("catalog base URL is empty")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+cmp.Or(source.Path, "/v1/models"), nil)
	if err != nil {
		return nil, err
	}
	host := strings.ToLower(req.URL.Hostname())
	if source.ExcludeHost != "" && (host == source.ExcludeHost || strings.HasSuffix(host, "."+source.ExcludeHost)) {
		return nil, nil
	}
	if value := env[source.AuthEnv]; value != "" {
		switch source.AuthMode {
		case "bearer":
			req.Header.Set("Authorization", "Bearer "+value)
		case "x-api-key":
			req.Header.Set("x-api-key", value)
		}
	}
	client := modelhttp.GatewayClient(env)
	var rows []proto.AgentModel
	switch source.Format {
	case "anthropic_messages":
		policy := modelcatalog.Policy{}
		if setting != nil {
			policy = modelcatalog.Policy(*setting)
		}
		var headers map[string]string
		if source.AuthMode == "messages_env" {
			if env["ANTHROPIC_AUTH_TOKEN"] == "" && env["ANTHROPIC_API_KEY"] == "" {
				return nil, nil
			}
			headers = env
		}
		for _, model := range modelcatalog.ReadMessagesModels(req, client, headers) {
			row := policy.ProviderModel(model.ProviderModel)
			row.Description = cmp.Or(row.Description, strings.TrimSpace(model.Description), i18n.T(i18n.En, "assistant-models_launchers.from_gateway"))
			rows = append(rows, row)
		}
	case "", "openai_models":
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			return nil, fmt.Errorf("catalog HTTP status %d", resp.StatusCode)
		}
		rows, err = parse(io.LimitReader(resp.Body, 16<<20), "json_data_models")
		if err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unknown HTTP catalog format %q", source.Format)
	}
	if source.IDFilter != "" {
		re, err := regexp.Compile(source.IDFilter)
		if err != nil {
			return nil, err
		}
		rows = slices.DeleteFunc(rows, func(row proto.AgentModel) bool { return !re.MatchString(row.ID) })
	}
	return rows, nil
}

func merge(rows, extra []proto.AgentModel, suffix string) []proto.AgentModel {
	rows = slices.Clone(rows)
	seen, offered := map[string]bool{}, map[string]bool{}
	for _, row := range extra {
		offered[row.ID] = true
	}
	for i, row := range rows {
		seen[strings.TrimSuffix(row.ID, suffix)] = true
		seen[strings.TrimSuffix(row.Resolved, suffix)] = true
		if row.ID != row.Resolved && offered[row.Resolved] {
			rows[i].ResolvedOffered = true
		}
	}
	for _, row := range extra {
		id := strings.TrimSuffix(row.ID, suffix)
		if !seen[id] {
			rows = append(rows, row)
			seen[id] = true
		}
	}
	return rows
}
