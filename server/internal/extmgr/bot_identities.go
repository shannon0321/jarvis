package extmgr

import (
	"context"
	"encoding/json"
	"time"

	"github.com/shannon0321/jarvis/server/internal/extwire"
)

// botIdentities reports only stable identifiers of enabled bots, such as an installed WeChat extension.
// The WeChat account label is localized and
// truncated, so it cannot identify conflicts; read only the bound user's ID from the sealed connector state.
func (h *Manager) botIdentities() []extwire.BotIdentity {
	if h.isMember() {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if !h.wechatIdentityEnabled() {
		return nil
	}
	data, err := h.secretsFor("wechat").Load(ctx)
	if err != nil || len(data) == 0 {
		return nil
	}
	if id := wechatIdentity(data); id != "" {
		return []extwire.BotIdentity{{Kind: "wechat", ID: id}}
	}
	return nil
}

func (h *Manager) wechatIdentityEnabled() bool {
	return !h.isMember() && h.connectors != nil && h.connectors.Get("wechat") != nil && h.connectors.Enabled("wechat")
}

func wechatIdentity(data []byte) string {
	var state struct {
		Creds *struct {
			UserID string `json:"user_id"`
		} `json:"creds"`
	}
	if json.Unmarshal(data, &state) == nil && state.Creds != nil {
		return state.Creds.UserID
	}
	return ""
}

// The WeChat program also saves its polling cursor and context token here. Only an identity change needs to
// rebuild the full extension report, which may include look assets; never compare or report the secret fields.
func (h *Manager) reportWeChatIdentity(ctx context.Context, data []byte) error {
	// Revocation also clears the credentials through connector.secrets, without connectorLogout. Do not wait
	// for the cached connector status: the same account can bind again before its next refresh.
	var err error
	if wechatIdentity(data) == "" {
		err = h.connectorChannelsUnbound(ctx, "wechat")
	}
	id := ""
	if h.wechatIdentityEnabled() {
		id = wechatIdentity(data)
	}
	h.reportMu.Lock()
	previous := ""
	for _, bot := range h.reportBotIdentities {
		if bot.Kind == "wechat" {
			previous = bot.ID
			break
		}
	}
	h.reportMu.Unlock()
	if id != previous {
		h.sendReport()
	}
	return err
}
