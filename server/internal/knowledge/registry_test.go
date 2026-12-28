package knowledge

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestMovePreservesIdentityUnknownFieldsRelationsAndRecallOwnership(t *testing.T) {
	t.Parallel()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	original := "knowledge/entities/runbooks/temperature.md"
	destination := "knowledge/guides/reading.md"
	raw := []byte("---\nentity_type: runbook\nentity_id: runbook:temperature\nrelations: [uses_tool|tool:thermometer]\ncustom: {retry: 2, enabled: true}\n---\n# Temperature check\n\n## Evidence\nAn example.\n")
	cases := recallFile{Cases: []recallCase{createRecallCase(original, "temperature check")}}
	fixture, _ := encodeRegistry(cases, true)
	for name, data := range map[string][]byte{original: raw, recallName(original): fixture} {
		if err := applyFile(root, name, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	before, err := parsePage(original, string(raw))
	if err != nil {
		t.Fatal(err)
	}
	name, entity, edges, err := projectRegistry(before)
	if err != nil {
		t.Fatal(err)
	}
	record, _ := encodeRegistry(entity, true)
	relation, _ := encodeRegistry(edges[0], false)
	for path, data := range map[string][]byte{name: record, relationPath(original): relation} {
		if err := applyFile(root, path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	c := Change{Operation: "move", Paths: []string{original, destination}}
	updates, err := planChanges(root, c, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if err := planRecall(root, c, ChangeResult{}, updates); err != nil {
		t.Fatal(err)
	}
	if err := planRegistry(root, updates); err != nil {
		t.Fatal(err)
	}
	if string(updates[destination].after) != string(raw) {
		t.Fatal("move changed unrelated frontmatter")
	}
	if updates[relationPath(original)].after != nil || updates[recallName(original)].after != nil {
		t.Fatal("old generated owners were retained")
	}
	var moved entityRecord
	if json.Unmarshal(updates[name].after, &moved) != nil || moved.Path != destination || moved.EntityID != "runbook:temperature" {
		t.Fatal("move changed the entity identity or failed to update its page")
	}
	if !strings.Contains(string(updates[relationPath(destination)].after), destination) ||
		!strings.Contains(string(updates[recallName(destination)].after), destination) {
		t.Fatal("new relation and recall files do not reference the moved page")
	}
}

func TestAPageWithoutADomainLearnsWhichThereAre(t *testing.T) {
	t.Parallel()
	domain := func(name string) string { return registryRoot + "/domains/" + name + ".json" }
	page := Article{Kind: "runbook", Questions: []string{"\u6c34\u6cf5", "pump"},
		Markdown: "# Pump\n\n\u6c34\u6cf5 pump\n\n## Evidence\n- 2026-01-01 test Checked."}
	s := newStore(t, "local", map[string]string{domain("optics"): `{"name":"Optics"}`, domain("hydraulics"): `{"name":"Hydraulics"}`})
	if _, err := s.engine.Create(t.Context(), page, "test/fixture"); err == nil || !strings.HasSuffix(err.Error(), `the store has: "hydraulics", "optics"`) {
		t.Fatalf("create: %v", err)
	}
	s = newStore(t, "local", map[string]string{domain("optics"): `{"name":"Optics"}`})
	if _, err := s.engine.Create(t.Context(), page, "test/fixture"); err != nil {
		t.Fatalf("with one domain: %v", err)
	}
	if meta, err := s.engine.Frontmatter(t.Context(), "knowledge/entities/runbooks/pump.md"); err != nil || meta["domain"] != "optics" {
		t.Fatalf("the only domain was not taken: %v %v", meta, err)
	}
}

// A merge can bring together a page and the loss of what it refers to. That is for whoever edits
// the page to mend, and must not stop every other write.
func TestAFaultOfAnotherPageStopsNoWrite(t *testing.T) {
	t.Parallel()
	const crane = "knowledge/entities/runbooks/crane.md"
	related := func(slug, relation string) string {
		return strings.Replace(runbookPage(slug, "Harbor "+slug, "Lower the boom."), "domain: operations\n", "domain: operations\nrelations: ["+relation+"]\n", 1)
	}
	s := newStore(t, "local", map[string]string{targetPage: runbookPage("target", "Cobalt manometer", "Read the amber dial."),
		crane: related("crane", "depends_on|runbook:lost")})
	if _, err := s.patch(t.Context(), "amber dial", "violet dial"); err != nil {
		t.Fatalf("a page with no fault of its own: %v", err)
	}
	change := func(c Change) error {
		c.Message = "knowledge: relate the pages"
		_, err := s.engine.Change(t.Context(), c)
		return err
	}
	if err := change(Change{Operation: "patch", Paths: []string{crane}, Add: map[string][]string{"relations": {"uses_tool|runbook:gone"}}}); err == nil || !strings.HasPrefix(err.Error(), crane+": knowledge relation") {
		t.Fatalf("another relation to nothing: %v", err)
	}
	if err := change(Change{Operation: "patch", Paths: []string{crane}, Add: map[string][]string{"relations": {"uses_tool|runbook:target"}}, Remove: map[string][]string{"relations": {"depends_on|runbook:lost"}}}); err != nil {
		t.Fatalf("mending it: %v", err)
	}
	if err := change(Change{Operation: "remove", Paths: []string{targetPage}}); err == nil || !strings.HasPrefix(err.Error(), crane+": ") {
		t.Fatalf("removing what another page refers to: %v", err)
	}
}

func TestCacheCurationPreservesSourceFieldsAndDerivesGraphIdentity(t *testing.T) {
	t.Parallel()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	name := "docs/feishu/documents/reference.md"
	raw := []byte("---\ntoken: synthetic-source\nupdate_time: 12\nsync_source: reference\ncustom_source: true\n---\n# Reference\n\nSynthetic evidence.\n")
	if err := applyFile(root, name, raw, 0600); err != nil {
		t.Fatal(err)
	}
	c := Change{Operation: "doc-index", Paths: []string{name}, Set: map[string]string{"domain": "example", "summary": "An indexed source."}}
	updates, err := planChanges(root, c, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	p, err := parsePage(name, string(updates[name].after))
	if err != nil {
		t.Fatal(err)
	}
	if p.Metadata.EntityID != "feishu:synthetic-source" || p.Metadata.Role != "reference" {
		t.Fatalf("curated cache identity = %s %s", p.Metadata.EntityID, p.Metadata.Role)
	}
	if p.body != "# Reference\n\nSynthetic evidence.\n" {
		t.Fatal("curation changed the cache body")
	}
	meta, err := pageMetadata(p.header)
	if err != nil || meta["token"] != "synthetic-source" || meta["custom_source"] != true || meta["update_time"] != 12 {
		t.Fatal("curation changed source-owned fields")
	}
	if err := planRegistry(root, updates); err != nil {
		t.Fatal(err)
	}
	if updates[entityPath("feishu_doc", p.Metadata.EntityID)].after == nil {
		t.Fatal("curated cache was not projected into the registry")
	}
}

func TestLegacyRelationsResolveSelfOnEitherEndpoint(t *testing.T) {
	t.Parallel()
	for _, test := range []struct{ raw, from, to string }{
		{"self|uses_tool|tool:reader", "runbook:guide", "tool:reader"},
		{"tool:reader|supports|self", "tool:reader", "runbook:guide"},
		{"uses_tool|tool:reader", "runbook:guide", "tool:reader"},
	} {
		from, verb, to := parseRelation("runbook:guide", test.raw)
		if from != test.from || to != test.to || verb == "" {
			t.Fatalf("relation %q did not resolve its owner", test.raw)
		}
	}
}

func TestExternalEntityRegistryNamesPreserveCase(t *testing.T) {
	t.Parallel()
	want := "knowledge_registry/entities/feishu_docs/ExampleToken9.json"
	if got := entityPath("feishu_doc", "feishu:ExampleToken9"); got != want {
		t.Fatalf("source registry path = %s, want %s", got, want)
	}
}
