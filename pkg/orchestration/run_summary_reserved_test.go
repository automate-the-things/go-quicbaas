// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package orchestration

import (
	"errors"
	"testing"
)

// TestRefuseReservedArtifacts_RunSummaryIsTheRunnersAlone: an API submission
// that names the run summary artifact, with or without an attempt suffix, is
// refused as invalid input; any other artifact passes.
func TestRefuseReservedArtifacts_RunSummaryIsTheRunnersAlone(t *testing.T) {
	for _, name := range []string{RunSummaryArtifactName, ArtifactNameForAttempt(RunSummaryArtifactName, 3)} {
		err := RefuseReservedArtifacts([]Artifact{{Name: "notes"}, {Name: name}})
		if !errors.Is(err, ErrInvalidInput) {
			t.Errorf("RefuseReservedArtifacts(%q) = %v, want ErrInvalidInput", name, err)
		}
	}
	if err := RefuseReservedArtifacts([]Artifact{{Name: "notes"}, {Name: "run_summary_notes"}}); err != nil {
		t.Errorf("an ordinary artifact was refused: %v", err)
	}
}
