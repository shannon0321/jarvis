package extwire

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
)

// An extension's token opens the routes of the scopes the user granted the extension and
// no other; the manager made the token and checks it (extensions.authorize), with this table of the hub's routes.

// RouteScopes are the routes an extension's token may call, by the pattern they are registered with, and the scope
// each needs. A route not here is for full credentials only. Deciding that a new route is open to extensions means
// giving it its scope from its domain's own file, extwire/<domain>_scopes.go, through addRouteScopes, as
// inbox_scopes.go does: the literal below keeps the entries it has and takes no new key (TestCentralListsTakeNoNewName
// in internal/archguard). TestRouteScopes keeps the list
// of every route and what was decided for it, server/internal/hub/testdata/route_scopes.txt.
var RouteScopes = map[string]string{
	"GET /api/v1/sessions/archived":                              ScopeAgentsRead,
	"GET /api/v1/sessions":                                       ScopeAgentsRead,
	"GET /api/v1/sessions/{mid}/{sid}/info":                      ScopeAgentsRead,
	"GET /api/v1/sessions/{mid}/{sid}/items":                     ScopeAgentsRead,
	"GET /api/v1/sessions/{mid}/{sid}/items/{iid}/full":          ScopeAgentsRead,
	"GET /api/v1/sessions/{mid}/{sid}/items/{iid}/image":         ScopeAgentsRead,
	"GET /api/v1/sessions/{mid}/{sid}/items/{iid}/visualization": ScopeAgentsRead,
	"GET /api/v1/sessions/{mid}/{sid}/screen":                    ScopeAgentsRead,
	"GET /api/v1/interactions":                                   ScopeAgentsRead,
	"GET /api/v1/interactions/history":                           ScopeAgentsRead,
	"GET /api/v1/agents":                                         ScopeAgentsRead,
	"GET /api/v1/agents/sessions":                                ScopeAgentsRead,
	"GET /api/v1/agents/sessions/{id}":                           ScopeAgentsRead,
	"GET /api/v1/agents/sessions/{id}/messages":                  ScopeAgentsRead,
	"GET /api/v1/agents/sessions/{id}/avatar":                    ScopeAgentsRead,
	"GET /api/v1/workspaces":                                     ScopeAgentsRead,
	"GET /api/v1/saved-agent-searches":                           ScopeAgentsRead,
	"POST /api/v1/sessions":                                      ScopeAgentsControl,
	"POST /api/v1/sessions/{mid}/{sid}/messages":                 ScopeAgentsControl,
	"POST /api/v1/sessions/{mid}/{sid}/interrupt":                ScopeAgentsControl,
	"POST /api/v1/sessions/{mid}/{sid}/queue":                    ScopeAgentsControl,
	"POST /api/v1/sessions/{mid}/{sid}/queue/send-now":           ScopeAgentsControl, // #6088
	"POST /api/v1/sessions/{mid}/{sid}/seen":                     ScopeAgentsControl,
	"POST /api/v1/sessions/{mid}/{sid}/rename":                   ScopeAgentsControl,
	"POST /api/v1/sessions/{mid}/{sid}/modes":                    ScopeAgentsPermissionMode,
	"POST /api/v1/interactions/{id}/resolve":                     ScopeAgentsControl,
	"POST /api/v1/agents/sessions/{id}/messages":                 ScopeAgentsControl,
	"POST /api/v1/agents/sessions/{id}/read":                     ScopeAgentsControl,
	"GET /api/v1/machines":                                       ScopeMachinesRead,
	"GET /api/v1/machines/{id}/metrics":                          ScopeMachinesRead,
	"GET /api/v1/machines/{id}/usage":                            ScopeMachinesRead,
	"GET /api/v1/machines/{mid}/stat":                            ScopeMachinesRead,
	"POST /api/v1/notify":                                        ScopeNotify,
	"GET /api/v1/assistant":                                      ScopeAssistantAsk,
	"GET /api/v1/assistant/capabilities":                         ScopeAssistantAsk,
	"POST /api/v1/assistant/conversations":                       ScopeAssistantAsk,
	"GET /api/v1/assistant/conversations/{id}/feed":              ScopeAssistantAsk,
	// The todos (the assistant's, relayed): reading them, adding, editing and attaching agents and spaces, and writing
	// outcome decisions (an extension writes no other source). Deleting a todo, superseding decisions, the done check, a
	// retry and the owner's own marks (seen, restored, Someday) stay with full credentials. Backend worktree
	// inspection and changes also require full credentials, as do the machine worktree routes.
	"GET /api/v1/todos/{id}/workspace-rules":            ScopeTodosRead,
	"PUT /api/v1/todos/{id}/workspace-rules":            ScopeTodosWrite,
	"POST /api/v1/todos/{id}/workspace-naming/preview":  ScopeTodosWrite,
	"POST /api/v1/assistant/workspace-naming/preview":   ScopeTodosWrite,
	"GET /api/v1/todos/{id}/repositories":               ScopeTodosRead,
	"PUT /api/v1/todos/{id}/repositories":               ScopeTodosWrite,
	"GET /api/v1/todos":                                 ScopeTodosRead,
	"GET /api/v1/todos/{id}":                            ScopeTodosRead,
	"GET /api/v1/todos/{id}/decisions":                  ScopeTodosRead,
	"POST /api/v1/todos":                                ScopeTodosWrite,
	"PATCH /api/v1/todos/{id}":                          ScopeTodosWrite,
	"POST /api/v1/todos/{id}/decisions":                 ScopeTodosWrite,
	"PUT /api/v1/todos/{id}/agents/{mid}/{sid}":         ScopeTodosWrite,
	"DELETE /api/v1/todos/{id}/agents/{mid}/{sid}":      ScopeTodosWrite,
	"PUT /api/v1/todos/{id}/spaces/{mid}/{space...}":    ScopeTodosWrite,
	"DELETE /api/v1/todos/{id}/spaces/{mid}/{space...}": ScopeTodosWrite,
	// Another extension's own HTTP: the scope names which (ExtensionCallScope).
	"/api/v1/extensions/{id}/": ScopeCallPrefix,
}

// ExtensionRoute is the scope an extension's token needs on the route of pattern. ok is false for a route no extension
// opens, whatever its manager granted it: one for full credentials only, or one whose scope only a device's credential
// may hold. The manager judges its tokens by it, and the hub bounds every manager's verdict with it.
func ExtensionRoute(pattern string) (scope string, ok bool) {
	scope = RouteScopes[pattern]
	return scope, scope != "" && scope != ScopeDecisionsWrite && !A2ACredentialScope(scope)
}

// ExtensionCallScope is the scope a request to an extension's own HTTP needs (extensions.call:<id>); "" for the hub's
// routes under /api/v1/extensions/<id>/-/, which are no extension's to open. path is the escaped path, the one the
// manager's mux routes the request by: its segments are read as the mux reads them (each one unescaped on its own), so
// an escaped "-" is the hub's "-" and an escaped "/" stays inside the id.
func ExtensionCallScope(path string) string {
	rest, ok := strings.CutPrefix(path, "/api/v1/extensions/")
	if !ok {
		return ""
	}
	rawID, after, _ := strings.Cut(rest, "/")
	rawNext, _, _ := strings.Cut(after, "/")
	id, err := url.PathUnescape(rawID)
	if err != nil {
		return ""
	}
	next, err := url.PathUnescape(rawNext)
	if err != nil || id == "" || id == "-" || next == "-" {
		return ""
	}
	return ScopeCallPrefix + id
}

// addRouteScopes opens a domain's routes to extension tokens: it gives each its scope in RouteScopes. A domain calls it
// from an init() in its own file, extwire/<domain>_scopes.go, with a map literal of its routes (inbox_scopes.go). It
// panics on an entry mergeRouteScopes refuses, so a route decided twice stops every program and test that imports
// extwire at start-up, at the line that decided it again.
func addRouteScopes(scopes map[string]string) {
	if err := mergeRouteScopes(RouteScopes, scopes); err != nil {
		panic(err)
	}
}

// The reasons mergeRouteScopes refuses an entry.
var (
	errRouteScopeTaken   = errors.New("the route has a scope already, and a route's scope is decided in one place")
	errRouteScopeNoRoute = errors.New("the route is no pattern: a method, a space and a path, or a path alone")
	errRouteScopeNoScope = errors.New("the route names no scope")
)

// mergeRouteScopes adds scopes to table when it can take every one of them. Otherwise it returns why the first it
// cannot take (in route order) is refused and leaves table as it was. Each route must be a pattern as routes are
// registered (isRoutePattern) that table does not have yet, and must name a scope.
func mergeRouteScopes(table, scopes map[string]string) error {
	for _, route := range slices.Sorted(maps.Keys(scopes)) {
		if !isRoutePattern(route) {
			return fmt.Errorf("extwire: route scope %q: %w", route, errRouteScopeNoRoute)
		}
		if scopes[route] == "" {
			return fmt.Errorf("extwire: route %q: %w", route, errRouteScopeNoScope)
		}
		if had, ok := table[route]; ok {
			return fmt.Errorf("extwire: route %q needs %q in RouteScopes: %w", route, had, errRouteScopeTaken)
		}
	}
	maps.Copy(table, scopes)
	return nil
}

// isRoutePattern says whether route is written as RouteScopes' keys are: a method, one space and a path ("GET
// /api/v1/inbox"), or a path alone, for a prefix ("/api/v1/extensions/{id}/"). A path starts with / and holds no space.
func isRoutePattern(route string) bool {
	method, path, ok := strings.Cut(route, " ")
	if !ok {
		path = method
	} else if method == "" {
		return false
	}
	return strings.HasPrefix(path, "/") && !strings.ContainsAny(path, " \t\r\n")
}
