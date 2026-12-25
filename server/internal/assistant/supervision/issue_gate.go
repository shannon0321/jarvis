package supervision

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// DeliveryIssues reads linked issues through the Manager's repository providers.
type DeliveryIssues interface {
	Links(context.Context, string) ([]string, error)
	GitHubTarget(string) (repo string, number int, ok bool)
	GitHubState(context.Context, string, int) (state string, disconnected bool, err error)
	ProviderState(context.Context, string) (host, state string, err error)
	OpenError(task, url, state string) error
}

// DeliveryScope is how a task was planned: read-only (it delivers no merge).
type DeliveryScope struct {
	Readonly bool
}

// VerifyIssueDelivery checks delivery after the review's decision and criterion gates.
func (d *Domain) VerifyIssueDelivery(ctx context.Context, task, gate string, scope func() DeliveryScope) (string, error) {
	switch gate {
	case "off":
		return "", nil
	case "merged":
		s := scope()
		if s.Readonly {
			return "", nil
		}
	}

	links, err := d.issues.Links(ctx, task)
	if err != nil {
		d.logf("task %s: linked repository issues temporarily unverifiable: %v", task, err)
		return "", unavailableIssue(task, task, err)
	}

	var notes strings.Builder
	for _, link := range links {
		note, err := d.checkIssue(ctx, task, link, gate)
		if err != nil {
			return "", err
		}
		notes.WriteString(note)
	}
	return notes.String(), nil
}

func unavailableIssue(task, link string, err error) error {
	return fmt.Errorf("%s", i18n.T(i18n.En, "assistant-reports.delivery_verification_unavailable",
		i18n.Args{"task": task, "pr": link, "reason": fmt.Sprint(err)}))
}

func (d *Domain) checkIssue(ctx context.Context, task, link, gate string) (string, error) {
	if repo, number, ok := d.issues.GitHubTarget(link); ok {
		call, cancel := context.WithTimeout(ctx, 20*time.Second)
		state, disconnected, err := d.issues.GitHubState(call, repo, number)
		cancel()
		if err != nil {
			if gate == "merged" && disconnected {
				d.logf("task %s: linked issue %s not checked: GitHub is not connected (%v)", task, link, err)
				return i18n.T(i18n.En, "assistant-reports.delivery_host_not_connected", i18n.Args{"pr": link, "host": "github.com"}), nil
			}
			d.logf("task %s: linked issue %s temporarily unverifiable: %v", task, link, err)
			return "", unavailableIssue(task, link, err)
		}
		if state == "closed" {
			return "", nil
		}
		return "", d.openIssue(task, link, state)
	}

	host, state, err := d.issues.ProviderState(ctx, link)
	if err != nil {
		d.logf("task %s: issue %s not checked on %s: %v", task, link, host, err)
		return i18n.T(i18n.En, "assistant-reports.delivery_host_unchecked", i18n.Args{"pr": link, "host": host, "reason": err.Error()}), nil
	}
	if state == "" || strings.EqualFold(state, "closed") {
		return "", nil
	}
	return "", d.openIssue(task, link, state)
}

func (d *Domain) openIssue(task, link, state string) error {
	d.logf("task %s: accepted refused (delivery gate): %s: %s", task, link, cmp.Or(strings.TrimSpace(state), "open"))
	return d.issues.OpenError(task, link, state)
}
