package extmgr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/shannon0321/jarvis/server/internal/extension"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/selfsettings"
)

// extensions.download_mirrors: where the extension market downloads from when its own addresses are slow or blocked
// (Settings › Hub used to edit it; GET / PUT …/market-settings). The same record and the same check as the route.
func (h *Manager) downloadMirrorsSetting() selfsettings.Setting {
	title := ss(h.userLang(), "title_download_mirrors")
	return selfsettings.Setting{Key: "extensions.download_mirrors", Title: title,
		About: "mirrors the extension market downloads through: the registry's and the catalog's, each an https address or \"\" for none (the market's own address); " +
			"applies to the next market read",
		Value: `{"registry_mirror": "https://…" or "", "catalog_mirror": "https://…" or ""}; both fields, "" clears one`,
		Get: func(ctx context.Context) (string, error) {
			m, err := h.marketSettings(ctx)
			if err != nil {
				return "", err
			}
			raw, _ := json.Marshal(m)
			return string(raw), nil
		},
		Set: func(ctx context.Context, v json.RawMessage) (*selfsettings.Change, error) {
			var in extension.MarketMirrors
			dec := json.NewDecoder(bytes.NewReader(v))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&in); err != nil {
				return nil, errors.New(`value must be {"registry_mirror", "catalog_mirror"}`)
			}
			if err := extension.ValidateMarketMirrors(in); err != nil {
				return nil, fmt.Errorf("a mirror must be a valid https address: %w", err)
			}
			before, err := h.marketSettings(ctx)
			if err != nil {
				return nil, err
			}
			l := h.userLang()
			if before == in {
				return &selfsettings.Change{Summary: ss(l, "no_change", i18n.Args{"title": title})}, nil
			}
			if h.store == nil {
				return nil, errors.New("no database on this manager")
			}
			show := func(m extension.MarketMirrors) string {
				return fmt.Sprintf("registry %s, catalog %s", selfsettings.OrNone(m.RegistryMirror), selfsettings.OrNone(m.CatalogMirror))
			}
			return &selfsettings.Change{Summary: changeSummary(l, title, show(before), show(in)),
				Apply: func(ctx context.Context, _ map[string]string) (string, error) {
					if err := h.store.PutSetting(ctx, marketSettingsKey, in); err != nil {
						return "", err
					}
					return "The marketplace mirrors are saved.", nil
				}}, nil
		}}
}
