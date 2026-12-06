package objectscope

import "testing"

func TestIsRegistryKey(t *testing.T) {
	for _, key := range []string{"registry_blob:x", "registry_blob_repo:x", "registry_blob_size:x", "registry_manifest:x", "registry_tag:x", "registry_session:x"} {
		if !IsRegistryKey(key) {
			t.Errorf("IsRegistryKey(%q) = false", key)
		}
	}
	for _, key := range []string{"", "bucket:registry_blob:x", "registry_blobs", "registry:x", "tenant/a/registry_tag:x"} {
		if IsRegistryKey(key) {
			t.Errorf("IsRegistryKey(%q) = true", key)
		}
	}
}
