package buildgates

import (
	"strings"
	"testing"
)

// TestSPECBarrierRowCitations: the SPEC barrier row cites the issues that
// carry its claims, and no longer cites the superseded #1559 or #1497.
func TestSPECBarrierRowCitations(t *testing.T) {
	spec := readRepoFile(t, "docs", "SPEC.md")
	var row string
	for _, line := range strings.Split(spec, "\n") {
		if strings.HasPrefix(line, "| barrier |") {
			row = line
			break
		}
	}
	if row == "" {
		t.Fatal("docs/SPEC.md has no line starting \"| barrier |\"")
	}
	for _, want := range []string{
		"go-quicbaas has no seal service of its own (#1650)",
		"Shamir shares, recovery keys and PINs are not held in plain strings (#237)",
		"The master passphrase is not forced into argv (#226)",
		"belongs to go-qrdb (#1650)",
	} {
		if !strings.Contains(row, want) {
			t.Errorf("SPEC barrier row is missing %q", want)
		}
	}
	for _, stale := range []string{"#1559", "#1497"} {
		if strings.Contains(row, stale) {
			t.Errorf("SPEC barrier row still cites %s", stale)
		}
	}
}
