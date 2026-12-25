package proto

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestHarnessContractsRoundTrip(t *testing.T) {
	for _, domain := range []struct {
		name string
		defs map[string]func() any
	}{
		{"envelope", envelopeDefs},
		{"harness-caps", harnessCapsDefs},
	} {
		t.Run(domain.name, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("../../../spec/fixtures", domain.name, "cases.json"))
			if err != nil {
				t.Fatal(err)
			}
			var fixture struct {
				Cases []struct {
					Name       string
					Definition string
					Sample     json.RawMessage
				}
			}
			if err := json.Unmarshal(raw, &fixture); err != nil {
				t.Fatal(err)
			}
			for _, c := range fixture.Cases {
				t.Run(c.Name, func(t *testing.T) {
					value := domain.defs[c.Definition]()
					if err := json.Unmarshal(c.Sample, value); err != nil {
						t.Fatal(err)
					}
					got, err := json.Marshal(value)
					if err != nil {
						t.Fatal(err)
					}
					var want, actual any
					if err := json.Unmarshal(c.Sample, &want); err != nil {
						t.Fatal(err)
					}
					if err := json.Unmarshal(got, &actual); err != nil {
						t.Fatal(err)
					}
					if !reflect.DeepEqual(actual, want) {
						t.Fatalf("round trip = %s, want %s", got, c.Sample)
					}
				})
			}
		})
	}
}
