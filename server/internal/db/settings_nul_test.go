package db

import (
	"context"
	"strings"
	"testing"
)

// jsonb refuses a NUL character anywhere in a document: the error names the setting, and nothing is written.
func TestASettingWithANULNamesItsKeyAndIsNotWritten(t *testing.T) {
	d, ctx := open(t), context.Background()
	bad := map[string]int{"m\x00dir": 1}
	if err := d.PutSetting(ctx, "test.nul", bad); err == nil || !strings.Contains(err.Error(), `"test.nul"`) {
		t.Fatalf("PutSetting err = %v, want one that names the key", err)
	}
	if err := d.PutSettings(ctx, map[string]any{"test.nul": bad}); err == nil || !strings.Contains(err.Error(), `"test.nul"`) {
		t.Fatalf("PutSettings err = %v", err)
	}
	if err := d.PutSettingIfUnset(ctx, "test.nul", bad); err == nil {
		t.Fatal("PutSettingIfUnset took a NUL")
	}
	var got map[string]int
	if found, err := d.Setting(ctx, "test.nul", &got); err != nil || found {
		t.Fatalf("found %v err %v", found, err)
	}
	// The text of an escape is not a NUL.
	if err := d.PutSetting(ctx, "test.nul", map[string]string{`\u0000`: `\u0000`}); err != nil {
		t.Fatal(err)
	}
}
