package profile

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/modelhttp"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"

	"golang.org/x/sync/singleflight"

	codexharness "github.com/shannon0321/jarvis/server/internal/node/harness/codex"
)

// A managed Codex provider's gateway may serve Codex's own model catalog: each model's context window, compaction
// limit, thinking levels and instructions, in the shape Codex reads from its backend (codex-rs ModelInfo). Without it
// Codex treats the gateway as OpenAI: its picker lists the bundled OpenAI models and a model only the gateway has runs
// on fallback metadata. Codex reads a catalog from a provider's model_catalog_url (0.156 and later; by default since
// 0.161, when api_key_model_discovery became stable), asking `<url>?client_version=<its version>` with the provider's
// key. Once a provider has one, it is the only list Codex uses: one that fails leaves Codex with no list, so the
// URL is passed only where the node found a catalog there, and kept through a probe that could not tell.
//
// The node looks for it by the answer's shape, never the gateway's name ("Gateway model
// catalog"): the probe asks what Codex would, and a catalog is an object whose `models` are Codex model entries.

// codexCatalogPaths are where, below the provider's base URL (the one ending in /v1), a gateway may serve the catalog,
// most likely first: Codex's own path for its backend's catalog (some gateways answer it in Codex's shape when the
// request carries client_version, and with OpenAI's list otherwise), then /codex/models (a gateway that keeps /models
// for OpenAI's list).
var codexCatalogPaths = []string{"/models", "/codex/models"}

// codexCatalogTimeout bounds the whole probe (both paths at once), as Codex bounds its own catalog request.
var codexCatalogTimeout = 5 * time.Second

// codexCatalogTTL: an answer, a catalog or none, is fresh this long per gateway, key, proxy and Codex version.
const codexCatalogTTL = 10 * time.Minute

// codexCatalogRetry: after a probe that could not tell (no answer in time, a 5xx, 408 or 429), or a codex --version
// that failed, it is tried again this soon; a catalog found before is kept meanwhile.
const codexCatalogRetry = time.Minute

// codexCatalogMost is the most of an answer the probe reads; a larger one is not taken for a catalog.
const codexCatalogMost = 32 << 20

const codexVersionTimeout = 5 * time.Second

// codexCatalogAnswer is what the probe last learned of a gateway.
type codexCatalogAnswer struct {
	url   string    // the catalog, "" for none
	at    time.Time // when the gateway said so
	fresh time.Time // until when it is not asked again
}

// Discovery owns the cached native CLI version and model catalog observations.
type Discovery struct {
	now        func() time.Time
	lookup     func() (string, error)
	runVersion func(context.Context, string) ([]byte, error)
	catalog    struct {
		sync.Mutex
		got    map[string]codexCatalogAnswer
		flight singleflight.Group
	}
	version struct {
		sync.Mutex
		stamp, version string
		read           bool
		until          time.Time
	}
	missing struct {
		sync.Mutex
		until time.Time
	}
}

func NewDiscovery(now func() time.Time, lookup func() (string, error), runVersion func(context.Context, string) ([]byte, error)) *Discovery {
	d := &Discovery{now: now, lookup: lookup, runVersion: runVersion}
	d.catalog.got = make(map[string]codexCatalogAnswer)
	return d
}

// CatalogInput is what a provider's catalog lookup depends on, as its codex will see it (managedEnv: the
// provider's own env included): the gateway, the key and the proxies, with id naming them for one lookup at a time.
type CatalogInput struct {
	Name, Base, Key string
	id              string
	Env             map[string]string
}

func NewCatalogInput(name string, own, ambient []string) (CatalogInput, bool) {
	base, key := strings.TrimRight(shellcmd.EnvValue(own, "OPENAI_BASE_URL"), "/"), shellcmd.EnvValue(own, "OPENAI_API_KEY")
	if u, err := url.Parse(base); base == "" || key == "" || err != nil || u.RawQuery != "" || u.Fragment != "" {
		return CatalogInput{}, false
	}
	env := map[string]string{}
	for _, kv := range append(slices.Clone(ambient), own...) {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	sum := sha256.Sum256([]byte(key))
	id := strings.Join([]string{base, hex.EncodeToString(sum[:]), env["http_proxy"], env["HTTP_PROXY"], env["https_proxy"],
		env["HTTPS_PROXY"], env["no_proxy"], env["NO_PROXY"]}, "\x00")
	return CatalogInput{Name: name, Base: base, Key: key, id: id, Env: env}, true
}

func (d *Discovery) Catalog(ctx context.Context, in CatalogInput, logf func(string, ...any)) (catalog, codex string) {
	exe, version := d.Version(ctx)
	if !codexharness.ReadsCatalog(version) {
		return "", ""
	}
	cacheKey := version + "\x00" + in.id
	ask := func() (any, error) {
		found, sure := ProbeCatalog(context.WithoutCancel(ctx), in.Base, in.Key, version, in.Env)
		now := d.now()
		d.catalog.Lock()
		defer d.catalog.Unlock()
		prev, had := d.catalog.got[cacheKey]
		a := codexCatalogAnswer{url: found, at: now, fresh: now.Add(codexCatalogTTL)}
		if found == "" && !sure {
			a.fresh = now.Add(codexCatalogRetry)
			if had && prev.url != "" { // a gateway that did not answer this time still has the catalog it had
				a.url, a.at = prev.url, prev.at
			}
		}
		if logf != nil && found != "" && prev.url != found { // the path only: a base URL can carry credentials
			logf("launcher %s: its gateway serves Codex's model catalog (%s below its base URL)", in.Name, strings.TrimPrefix(found, in.Base))
		}
		if !had && len(d.catalog.got) >= 64 {
			d.catalog.got = map[string]codexCatalogAnswer{}
		}
		d.catalog.got[cacheKey] = a
		return a.url, nil
	}
	d.catalog.Lock()
	a, ok := d.catalog.got[cacheKey]
	d.catalog.Unlock()
	if !ok {
		ch := d.catalog.flight.DoChan(cacheKey, ask)
		select {
		case res := <-ch:
			a.url, _ = res.Val.(string)
		case <-ctx.Done():
			return "", ""
		}
	} else if !d.now().Before(a.fresh) {
		// Revalidate stale answers in the background so launches do not block on /models again.
		d.catalog.flight.DoChan(cacheKey, ask)
	}
	if a.url == "" {
		return "", ""
	}
	return a.url, exe
}

// ProbeCatalog asks each of codexCatalogPaths below base at once, as Codex would ask its model_catalog_url, and
// is the first, in that order, that answers with a catalog. With none, sure says whether every path answered (an
// answer that is no catalog), not an error, no answer in time, a body that did not arrive whole in time or a status
// that may pass (5xx, 408, 429).
func ProbeCatalog(ctx context.Context, base, key, version string, env map[string]string) (catalog string, sure bool) {
	const (
		none = iota
		found
		unsure
	)
	ctx, cancel := context.WithTimeout(ctx, codexCatalogTimeout)
	defer cancel()
	client := modelhttp.GatewayClient(env) // no redirect: Codex follows none for a catalog either
	got := make([]chan int, len(codexCatalogPaths))
	for i, path := range codexCatalogPaths {
		got[i] = make(chan int, 1)
		go func() {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path+"?"+url.Values{"client_version": {codexharness.CatalogClientVersion(version)}}.Encode(), nil)
			if err != nil {
				got[i] <- none
				return
			}
			req.Header.Set("Authorization", "Bearer "+key)
			req.Header.Set("Accept", "application/json")
			modelhttp.SetDefaultUserAgent(req.Header) // Persona's own request, as its other gateway requests (#8775)
			modelhttp.SetOpenCodeSession(req.Header, req.URL.String(), env[modelhttp.OpenCodeSessionEnv])
			resp, err := client.Do(req)
			switch {
			case err != nil:
				got[i] <- unsure
				return
			case resp.StatusCode >= 500, resp.StatusCode == http.StatusRequestTimeout, resp.StatusCode == http.StatusTooManyRequests:
				resp.Body.Close()
				got[i] <- unsure
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				got[i] <- none
				return
			}
			body, err := io.ReadAll(io.LimitReader(resp.Body, codexCatalogMost+1))
			switch {
			case err != nil: // cut off, or past the probe's time: an answer that did not arrive says nothing
				got[i] <- unsure
			case len(body) <= codexCatalogMost && codexharness.IsModelCatalog(body):
				got[i] <- found
			default:
				got[i] <- none
			}
		}()
	}
	sure = true
	for i, path := range codexCatalogPaths {
		switch <-got[i] {
		case found:
			return base + path, true
		case unsure:
			sure = false
		}
	}
	return "", sure
}

// codexVersion is this computer's codex (agentExecutable's) and its version (codexVersionAt).
func (d *Discovery) Version(ctx context.Context) (exe, version string) {
	d.missing.Lock()
	missing := d.now().Before(d.missing.until)
	d.missing.Unlock()
	if missing {
		return "", ""
	}
	exe, err := d.lookup()
	if err != nil {
		d.missing.Lock()
		d.missing.until = d.now().Add(codexCatalogRetry)
		d.missing.Unlock()
		return "", ""
	}
	return exe, d.VersionAt(ctx, exe)
}

// codexVersionAt reads the installed executable's version for capability selection on a requested launch.
func (d *Discovery) VersionAt(ctx context.Context, exe string) string {
	st, err := os.Stat(exe)
	if err != nil {
		return ""
	}
	stamp := exe + "\x00" + st.ModTime().String() + "\x00" + strconv.FormatInt(st.Size(), 10)
	d.version.Lock()
	fresh := d.version.stamp == stamp && d.now().Before(d.version.until)
	version := d.version.version
	d.version.Unlock()
	if fresh {
		return version
	}
	return d.readVersion(ctx, exe, stamp)
}

// readCodexVersion runs `exe --version` and keeps what it says for stamp: a version for codexCatalogTTL, a failed run
// for codexCatalogRetry (a version read before for stamp stays meanwhile). A run cut short by ctx keeps nothing: the
// caller gave up, codex said nothing.
func (d *Discovery) readVersion(ctx context.Context, exe, stamp string) string {
	run, cancel := context.WithTimeout(ctx, codexVersionTimeout)
	defer cancel()
	out, err := d.runVersion(run, exe)
	if err != nil && ctx.Err() != nil {
		return ""
	}
	d.version.Lock()
	defer d.version.Unlock()
	if err != nil {
		if d.version.stamp == stamp && d.version.read {
			d.version.until = d.now().Add(codexCatalogRetry)
			return d.version.version
		}
		d.version.stamp, d.version.version, d.version.read = stamp, "", false
		d.version.until = d.now().Add(codexCatalogRetry)
		return ""
	}
	version := codexharness.ParseVersion(string(out))
	d.version.stamp, d.version.version, d.version.read = stamp, version, true
	d.version.until = d.now().Add(codexCatalogTTL)
	return version
}
