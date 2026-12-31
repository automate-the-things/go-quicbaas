package ociregistry

import (
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/internal/objectscope"
)

// The object-storage service refuses registry keys to every other caller by
// prefix; this pins those prefixes to the registry's entity types, so a new
// or renamed entity type cannot slip past the guard.
func TestRegistryEntityTypesAreRegistryKeys(t *testing.T) {
	for _, entityType := range []string{entityTypeBlob, entityTypeManifest, entityTypeTag, entityTypeBlobRepo, entityTypeBlobSize, entityTypeUploadPart, sessionEntityType} {
		key := objectKey(entityType, "repo/x")
		if !objectscope.IsRegistryKey(key) {
			t.Errorf("objectscope.IsRegistryKey(%q) = false for entity type %s", key, entityType)
		}
	}
}
