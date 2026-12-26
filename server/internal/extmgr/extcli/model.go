package extcli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// The extension model's commands, next to extensionUsage's.
const extensionModelUsage = `  contributions <id>                its contributions and their switches
  contribution <id> <point>/<cid> on|off
                                    switch one contribution (a connector's is the connector's switch)`

func (c *Client) contributions(ctx context.Context, id string, stdout io.Writer) error {
	var d extensionDetail
	if err := c.Do(ctx, "GET", "/api/v1/extensions/"+url.PathEscape(id)+"/-/", nil, &d); err != nil {
		return err
	}
	printContributions(c.Lang(), stdout, d.Contributions)
	return nil
}

func (c *Client) setContribution(ctx context.Context, id, contribution, mode string, stdout io.Writer) error {
	if mode != "on" && mode != "off" {
		return errors.New(extensionModelUsage)
	}
	point, cid, ok := strings.Cut(contribution, "/")
	if !ok {
		return fmt.Errorf("%q is not <point>/<id>", contribution)
	}
	var d extensionDetail
	path := "/api/v1/extensions/" + url.PathEscape(id) + "/-/contributions/" + url.PathEscape(point) + "/" + url.PathEscape(cid)
	if err := c.Do(ctx, "PUT", path, map[string]bool{"enabled": mode == "on"}, &d); err != nil {
		return err
	}
	printContributions(c.Lang(), stdout, d.Contributions)
	return nil
}

type contributionView struct {
	Point      string `json:"point"`
	ID         string `json:"id"`
	Title      string `json:"title"`
	Enabled    bool   `json:"enabled"`
	CanDisable bool   `json:"can_disable"`
	Via        string `json:"via"`
}

func printContributions(l i18n.Lang, w io.Writer, cs []contributionView) {
	if len(cs) == 0 {
		fmt.Fprintln(w, i18n.T(l, "extmgr-cli.contributions_empty"))
	}
	for _, c := range cs {
		state := i18n.T(l, "extmgr-cli.switch_off")
		if c.Enabled {
			state = i18n.T(l, "extmgr-cli.switch_on")
		}
		note := ""
		switch {
		case c.Via == "connector":
			note = i18n.T(l, "extmgr-cli.contribution_via_connector")
		case !c.CanDisable:
			note = i18n.T(l, "extmgr-cli.contribution_fixed")
		}
		fmt.Fprintf(w, "%-28s %s  %s%s\n", c.Point+"/"+c.ID, state, c.Title, note)
	}
}
