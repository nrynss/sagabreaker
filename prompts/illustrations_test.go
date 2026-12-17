package prompts

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

// The richer drawings (T9.24) depend on these directives being present in
// the embedded prompt: layered composition, gradients for light and shadow,
// one named palette, posture and costume from the passage, one canvas for
// the book, scene/portrait conventions and a per-drawing size budget. This
// is a fixture test: it reads the embedded prompt, never a provider.
func TestIllustrationsPromptStyleContract(t *testing.T) {
	for _, want := range []string{
		"background", "middle ground", "foreground",
		"<linearGradient>", "fill-opacity",
		`One named palette, "Ink and Lamplight"`, "#2b2118", "#33414a",
		"posture and costume",
		`viewBox "0 0 320 200"`, "one hand at work",
		"Scene convention", "Portrait convention", "parchment",
		"4 KB to 16 KB",
		"256 KB", "64 KB", "512 elements",
	} {
		if !strings.Contains(Illustrations, want) {
			t.Errorf("illustrations prompt lost %q", want)
		}
	}
	// The old prompt asked for a different style; it must not creep back.
	for _, old := range []string{"at most four colours", "simple shapes"} {
		if strings.Contains(Illustrations, old) {
			t.Errorf("illustrations prompt still asks for %q", old)
		}
	}
}

// IllustrationsVersion is derived from the prompt bytes, so any style edit
// busts stored drawings. The pre-T9.24 prompt hashed to 9b6d1cfa659e; this
// test states that the version is the content hash and that it moved.
func TestIllustrationsVersionTracksContent(t *testing.T) {
	sum := sha256.Sum256([]byte(Illustrations))
	want := "illustrations-v" + hex.EncodeToString(sum[:])[:12]
	if IllustrationsVersion != want {
		t.Fatalf("IllustrationsVersion = %q, want content hash %q", IllustrationsVersion, want)
	}
	if IllustrationsVersion == "illustrations-v9b6d1cfa659e" {
		t.Fatal("IllustrationsVersion did not bump from the pre-T9.24 prompt")
	}
}
