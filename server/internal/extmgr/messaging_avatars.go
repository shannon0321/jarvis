package extmgr

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/remoteimage"
)

// A messaging source and a connector may share an ID and can be removed
// independently. An extension's public ID cannot start with an underscore.
func messagingAvatarCache(source string) string { return "_messaging-" + source }

// messagingAvatarMedia accepts a path within a source's media endpoint. Keep its
// escaped key and version query. A messaging avatar cannot name other source APIs.
func messagingAvatarMedia(ref string) (*url.URL, bool) {
	if !strings.HasPrefix(ref, "media/") {
		return nil, false
	}
	u, err := url.Parse(ref)
	if err != nil || u.Fragment != "" || strings.Contains(u.Path, "\\") {
		return nil, false
	}
	for _, segment := range strings.Split(u.Path, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return nil, false
		}
	}
	return u, true
}

func getMessagingResource(ctx context.Context, hp *hubExtension, source, path, query string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://plugin/api/v1/messaging/"+url.PathEscape(source)+"/"+path, nil)
	if err != nil {
		return nil, err
	}
	req.URL.RawQuery = query
	who := principalOf(ctx)
	req.Header.Set("X-Persona-Device", who.ID)
	req.Header.Set("X-Persona-Role", who.Role)
	return hp.proxy.Transport.RoundTrip(req) // fixed extension transport, no redirects
}

// messagingAvatar reads the unscaled original once from the registered process's
// transport. The caller's requested drawing sizes share that original.
func messagingAvatar(ctx context.Context, hp *hubExtension, source string, media *url.URL, account string) ([]byte, error) {
	end, err := hp.proc.BeginHTTP(ctx)
	if err != nil {
		return nil, err
	}
	defer end()
	q := media.Query()
	q.Del("token")
	q.Del("manager")
	q.Del("account")
	if account != "" {
		q.Set("account", account)
	}
	res, err := getMessagingResource(ctx, hp, source, media.EscapedPath(), q.Encode())
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("messaging media returned HTTP %d", res.StatusCode)
	}
	limit := int64(remoteimage.Avatars.MaxSource)
	if res.ContentLength > limit {
		return nil, &remoteimage.Error{Code: remoteimage.CodeTooLarge, Status: http.StatusRequestEntityTooLarge}
	}
	return io.ReadAll(io.LimitReader(res.Body, limit+1))
}
