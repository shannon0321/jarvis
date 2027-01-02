package managerstore

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
)

func TestProviderEndpointsAndHarnessBindingsCRUD(t *testing.T) {
	ctx := t.Context()
	store, err := Open(ctx, dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(store.Close)

	now := time.Date(2027, 1, 2, 8, 30, 0, 0, time.UTC)
	ep := ProviderEndpointRow{
		ID:            "ep_gateway",
		DisplayName:   "Shared Gateway",
		BaseURL:       "https://gw.example.com/v1",
		Protocol:      "openai_responses",
		Auth:          "bearer",
		KeySealed:     "sealed:key",
		HeadersSealed: "sealed:hdr",
		ModelsJSON:    json.RawMessage(`[{"id":"example-m1"}]`),
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	b1 := HarnessBindingRow{
		Name:         "codex-shared",
		EndpointID:   ep.ID,
		Harness:      "codex",
		Protocol:     "openai_responses",
		DefaultModel: "example-m1",
		OwnService:   "use",
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := store.SaveEndpointAndBinding(ctx, &ep, b1); err != nil {
		t.Fatalf("SaveEndpointAndBinding: %v", err)
	}

	// Bind a second CLI harness to the exact same endpoint without duplicating secrets.
	b2 := HarnessBindingRow{
		Name:               "agy-shared",
		EndpointID:         ep.ID,
		Harness:            "agy",
		Protocol:           "openai_chat",
		DefaultModel:       "example-m1",
		HarnessOptionsJSON: json.RawMessage(`{"gateway_mode":"gateway"}`),
		OwnService:         "use",
		CreatedAt:          now.Add(time.Second),
		UpdatedAt:          now.Add(time.Second),
	}
	if err := store.SaveEndpointAndBinding(ctx, nil, b2); err != nil {
		t.Fatalf("SaveEndpointAndBinding reuse: %v", err)
	}

	eps, err := store.ListProviderEndpoints(ctx)
	if err != nil || len(eps) != 1 || eps[0].ID != ep.ID || eps[0].KeySealed != "sealed:key" {
		t.Fatalf("ListProviderEndpoints = (%+v, %v)", eps, err)
	}
	bindings, err := store.ListHarnessBindings(ctx)
	if err != nil || len(bindings) != 2 || bindings[0].Name != "codex-shared" || bindings[1].Name != "agy-shared" {
		t.Fatalf("ListHarnessBindings = (%+v, %v)", bindings, err)
	}

	// Deleting a referenced endpoint must fail with ErrEndpointInUse.
	if _, err := store.DeleteProviderEndpoint(ctx, ep.ID); !errors.Is(err, ErrEndpointInUse) {
		t.Fatalf("DeleteProviderEndpoint(in use) err = %v, want ErrEndpointInUse", err)
	}

	// Deleting one binding keeps the shared endpoint alive for the other binding.
	if deleted, err := store.DeleteHarnessBinding(ctx, "codex-shared", true); err != nil || !deleted {
		t.Fatalf("DeleteHarnessBinding(codex-shared) = (%v, %v)", deleted, err)
	}
	if got, err := store.ProviderEndpoint(ctx, ep.ID); err != nil || got == nil {
		t.Fatalf("shared endpoint unexpectedly pruned: (%+v, %v)", got, err)
	}

	// Deleting the last binding with pruneOrphanEndpoint=true cleans up the non-standalone endpoint too.
	if deleted, err := store.DeleteHarnessBinding(ctx, "agy-shared", true); err != nil || !deleted {
		t.Fatalf("DeleteHarnessBinding(agy-shared) = (%v, %v)", deleted, err)
	}
	if got, err := store.ProviderEndpoint(ctx, ep.ID); err != nil || got != nil {
		t.Fatalf("orphan endpoint not pruned: (%+v, %v)", got, err)
	}

	// Standalone endpoints (Standalone: true) MUST survive deleting their last binding.
	standalone := ep
	standalone.ID = "ep_standalone"
	standalone.Standalone = true
	b3 := b1
	b3.Name = "codex-standalone"
	b3.EndpointID = standalone.ID
	if err := store.SaveEndpointAndBinding(ctx, &standalone, b3); err != nil {
		t.Fatalf("SaveEndpointAndBinding(standalone): %v", err)
	}
	if deleted, err := store.DeleteHarnessBinding(ctx, b3.Name, true); err != nil || !deleted {
		t.Fatalf("DeleteHarnessBinding(standalone) = (%v, %v)", deleted, err)
	}
	if got, err := store.ProviderEndpoint(ctx, standalone.ID); err != nil || got == nil || !got.Standalone {
		t.Fatalf("standalone endpoint was pruned on last binding delete: (%+v, %v)", got, err)
	}
	if err := store.SyncProviderEndpointsAndBindings(ctx, nil, nil, true, nil); err != nil {
		t.Fatalf("SyncProviderEndpointsAndBindings(empty): %v", err)
	}
	if got, err := store.ProviderEndpoint(ctx, standalone.ID); err != nil || got == nil {
		t.Fatalf("standalone endpoint was pruned on empty sync: (%+v, %v)", got, err)
	}
}
