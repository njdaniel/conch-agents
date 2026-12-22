package conchsrc

import (
	"encoding/json"
	"testing"
)

// recorder stands in for *testing.T to observe skips and failures.
type recorder struct{ skipped, failed bool }

func (*recorder) Helper()                 {}
func (r *recorder) Skipf(string, ...any)  { r.skipped = true }
func (r *recorder) Fatalf(string, ...any) { r.failed = true }

func TestMissingCheckout(t *testing.T) {
	tests := []struct {
		name, src, required string
		want                recorder
	}{
		{"skips by default", "", "", recorder{skipped: true}},
		{"fails when required", "", "1", recorder{failed: true}},
		{"fails on a missing file", t.TempDir(), "", recorder{failed: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("CONCH_SRC", tt.src)
			t.Setenv("CONCH_SRC_REQUIRED", tt.required)
			var got recorder
			ReadFile(&got, "no/such/file")
			if got != tt.want {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestFixture shows that a real checkout is readable. A3 tests the rules.
func TestFixture(t *testing.T) {
	var cases []json.RawMessage
	if err := json.Unmarshal(ReadFile(t, "pkg/schema/testdata/rules/mentions.json"), &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("the mention fixture is empty")
	}
}
