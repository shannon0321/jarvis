package extcli

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// The extension command says why the hub failed: a 502 the hub localized keeps its cause in detail (#5514).
func TestExtensionCLIReadsTheHubsReason(t *testing.T) {
	const cause = "market download: unexpected status 404"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apierr.Write(&testLocaleWriter{ResponseWriter: w, lang: i18n.FromRequest(r)}, http.StatusBadGateway, errors.New(cause))
	}))
	defer srv.Close()
	c := NewClient(strings.TrimPrefix(srv.URL, "http://"), "t", "")
	if err := c.Do(context.Background(), http.MethodPost, "/api/v1/extensions/demo/install", nil, nil); err == nil || !strings.Contains(err.Error(), cause) {
		t.Fatalf("%v, want the cause %q", err, cause)
	}
}

type testLocaleWriter struct {
	http.ResponseWriter
	lang i18n.Lang
}

func (w *testLocaleWriter) Lang() i18n.Lang { return w.lang }

func TestAttachedLine(t *testing.T) {
	since := time.Date(2025, 1, 2, 10, 42, 0, 0, time.FixedZone("", 9*3600)) // printed in its own zone, not this machine's
	for _, tt := range []struct {
		lang      i18n.Lang
		a         *extensionAttached
		withError bool
		want      string
	}{
		{i18n.ZhHans, nil, true, ""},
		{i18n.ZhHans, &extensionAttached{Online: true, Since: since}, true, "；独立运行，在线（自 01-02 10:42:00）"},
		{i18n.ZhHans, &extensionAttached{Since: since, Error: "not answering"}, true, "；独立运行，离线（自 01-02 10:42:00）：not answering"},
		{i18n.ZhHans, &extensionAttached{Since: since, Error: "not answering"}, false, "；独立运行，离线（自 01-02 10:42:00）"},
		{i18n.ZhHans, &extensionAttached{Version: "1.1.0"}, false, "；独立运行，离线；程序自报版本 1.1.0"},
		{i18n.En, &extensionAttached{Online: true, Since: since}, true, "; runs on its own, online (since 01-02 10:42:00)"},
		{i18n.En, &extensionAttached{Since: since, Error: "not answering"}, true, "; runs on its own, offline (since 01-02 10:42:00): not answering"},
		{i18n.En, &extensionAttached{Version: "1.1.0"}, false, "; runs on its own, offline; the program reports version 1.1.0"},
		{i18n.ZhHans, &extensionAttached{Online: true, Since: since}, true, "；独立运行，在线（自 01-02 10:42:00）"},
	} {
		if got := attachedLine(tt.lang, tt.a, tt.withError); got != tt.want {
			t.Errorf("attachedLine(%s, %+v, %v) = %q, want %q", tt.lang, tt.a, tt.withError, got, tt.want)
		}
	}
}
