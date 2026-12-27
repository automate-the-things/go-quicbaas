package objectscope

import "testing"

func TestIsRegistryKey(t *testing.T) {
	for _, key := range []string{"_oci-registry:registry_blob:x", "_oci-registry:registry_blob_size:x", "_oci-registry:registry_session:x", "_oci-registry:"} {
		if !IsRegistryKey(key) {
			t.Errorf("IsRegistryKey(%q) = false", key)
		}
	}
	// The registry's earlier key names are ordinary keys now: tenant objects
	// stored under them before the move stay reachable by their owners.
	for _, key := range []string{"", "registry_blob:x", "registry_blob_repo:x", "registry_blob_size:x", "registry_manifest:x", "registry_tag:x", "registry_session:x", "_oci-registry", "_oci-registryx:a", "bucket:_oci-registry:x"} {
		if IsRegistryKey(key) {
			t.Errorf("IsRegistryKey(%q) = true", key)
		}
	}
}
