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

package containerruntime

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc/workerimage"
)

// The worker image refresh can run on the in-process runtime.
var _ workerimage.Engine = (*JobRuntime)(nil)

// TestJobRuntime_ReleaseImage pins that a released build ID is deleted only
// when no name holds it, and that anything else is left alone.
func TestJobRuntime_ReleaseImage(t *testing.T) {
	t.Run("AnUnnamedImageIsDeleted", func(t *testing.T) {
		jr, doubles := newTestJobRuntime(t)
		hex := strings.Repeat("e", 64)
		doubles.images.images["sha256:"+hex] = imageRecord{ID: hex}

		jr.ReleaseImage(t.Context(), "sha256:"+hex)

		assert.Equal(t, []string{"sha256:" + hex}, doubles.images.removes)
		assert.NotContains(t, doubles.images.images, "sha256:"+hex)
	})

	t.Run("ANamedImageStays", func(t *testing.T) {
		jr, doubles := newTestJobRuntime(t)
		record := testImageRecord("reg/o/w:1", nil)
		record.ID = strings.Repeat("f", 64)
		doubles.images.images["reg/o/w:1"] = record

		jr.ReleaseImage(t.Context(), "sha256:"+record.ID)

		assert.Empty(t, doubles.images.removes)
		_, err := jr.InspectImage(t.Context(), "reg/o/w:1")
		require.NoError(t, err)
	})

	t.Run("AnImageNamedTwiceStays", func(t *testing.T) {
		jr, doubles := newTestJobRuntime(t)
		record := imageRecord{ID: strings.Repeat("b", 64), Names: []string{"reg/o/w:1", "reg/o/w:latest"}}
		doubles.images.images["reg/o/w:1"] = record
		doubles.images.images["reg/o/w:latest"] = record

		jr.ReleaseImage(t.Context(), "sha256:"+record.ID)

		assert.Empty(t, doubles.images.removes)
	})

	t.Run("NotAnIDIsANoOp", func(t *testing.T) {
		jr, doubles := newTestJobRuntime(t)
		doubles.images.images["reg/o/w:1"] = testImageRecord("reg/o/w:1", nil)

		for _, id := range []string{"", "reg/o/w:1", "sha256:xyz", strings.Repeat("c", 64)} {
			jr.ReleaseImage(t.Context(), id)
		}

		assert.Empty(t, doubles.images.removes)
		assert.Contains(t, doubles.images.images, "reg/o/w:1")
	})

	t.Run("AMissingImageIsANoOp", func(t *testing.T) {
		jr, doubles := newTestJobRuntime(t)

		jr.ReleaseImage(t.Context(), "sha256:"+strings.Repeat("a", 64))

		assert.Empty(t, doubles.images.removes)
	})

	t.Run("ARemovalFailureIsOnlyLogged", func(t *testing.T) {
		jr, doubles := newTestJobRuntime(t)
		hex := strings.Repeat("e", 64)
		doubles.images.images["sha256:"+hex] = imageRecord{ID: hex}
		doubles.images.removeErr = errors.New("image in use")

		jr.ReleaseImage(t.Context(), "sha256:"+hex)

		assert.Equal(t, []string{"sha256:" + hex}, doubles.images.removes)
	})
}
