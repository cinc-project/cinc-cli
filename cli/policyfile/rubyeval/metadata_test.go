package rubyeval

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMetadataVersionIsNormalizedLikeChef checks metadata.rb's version against
// Chef::Version, which reads "x.y" as "x.y.0" and drops leading zeros, and
// refuses anything else.
func TestMetadataVersionIsNormalizedLikeChef(t *testing.T) {
	engine := NewEngine()
	if err := engine.Available(); err != nil {
		t.Skipf("ruby.wasm runtime unavailable (offline?): %v", err)
	}
	cases := map[string]string{
		"1.2":     "1.2.0",
		"1.2.3":   "1.2.3",
		"01.02.3": "1.2.3",
		"10.0":    "10.0.0",
	}
	for in, want := range cases {
		md := writeMetadata(t, "name 'app'\nversion '"+in+"'\n")
		meta, err := engine.EvaluateMetadataFile(context.Background(), md)
		if err != nil {
			t.Fatalf("version %q: %v", in, err)
		}
		if meta.Version != want {
			t.Errorf("version %q = %q, want %q", in, meta.Version, want)
		}
	}

	md := writeMetadata(t, "name 'app'\nversion '1.2.3.4'\n")
	_, err := engine.EvaluateMetadataFile(context.Background(), md)
	if err == nil || !strings.Contains(err.Error(), "version '1.2.3.4', but a cookbook version has to look like x.y.z or x.y") {
		t.Errorf("version 1.2.3.4: err = %v, want chef's x.y.z message", err)
	}
}

func writeMetadata(t *testing.T, src string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "metadata.rb")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}
