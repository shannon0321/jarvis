package managerstore

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

func TestWorkspaceSnapshotsMachineScopedAndIndependent(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	for machine, data := range map[string]json.RawMessage{"machine-b": json.RawMessage(`{"workspaces":[]}`), "machine-a": json.RawMessage(`{"workspaces":[{"id":"old"}]}`)} {
		if err := d.SaveWorkspaceSnapshot(ctx, machine, data); err != nil {
			t.Fatal(err)
		}
	}
	replacement := json.RawMessage(`{"workspaces":[{"id":"new"}]}`)
	if err := d.SaveWorkspaceSnapshot(ctx, "machine-a", replacement); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []json.RawMessage{nil, json.RawMessage(`{broken`)} {
		if err := d.SaveWorkspaceSnapshot(ctx, "machine-a", bad); err == nil {
			t.Fatal("invalid snapshot accepted")
		}
	}
	if err := d.SaveWorkspaceSnapshot(ctx, "", replacement); err == nil {
		t.Fatal("empty machine accepted")
	}
	rows, err := d.ListWorkspaceSnapshots(ctx)
	if err != nil || len(rows) != 2 || rows[0].MachineID != "machine-a" || rows[1].MachineID != "machine-b" || rows[0].UpdatedAt.IsZero() {
		t.Fatalf("snapshots: %+v %v", rows, err)
	}
	var got, want any
	if err := json.Unmarshal(rows[0].Data, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(replacement, &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("replacement: %s", rows[0].Data)
	}
}
