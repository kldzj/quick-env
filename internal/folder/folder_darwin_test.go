//go:build darwin

package folder

import (
	"os"
	"testing"
)

func TestCanonicalUsesOnDiskCase(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	mkdir(t, T+"/Shop")
	if _, err := os.Stat(T + "/shop"); err != nil {
		t.Skip("case-sensitive volume")
	}
	for _, p := range []string{T + "/shop", T + "/SHOP"} {
		if got := mustCanonical(t, p); got != T+"/Shop" {
			t.Errorf("Canonical(%q) = %q, want %q", p, got, T+"/Shop")
		}
	}
}

// ü typed as u and a combining mark finds the folder stored with the one
// character ü, and Canonical spells it as stored.
func TestCanonicalUsesOnDiskNormalization(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	composed, decomposed := T+"/M\u00fcller", T+"/Mu\u0308ller"
	mkdir(t, composed)
	if _, err := os.Stat(decomposed); err != nil {
		t.Skip("volume doesn't match across normalization forms")
	}
	if got := mustCanonical(t, decomposed); got != composed {
		t.Errorf("Canonical(%q) = %q, want %q", decomposed, got, composed)
	}
}
