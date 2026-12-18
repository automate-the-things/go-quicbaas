package ociregistry

import "strings"

// encryptedLayerSuffix ends the media type of every layer in the ocicrypt
// encrypted-layer format, such as
// application/vnd.oci.image.layer.v1.tar+gzip+encrypted.
const encryptedLayerSuffix = "+encrypted"

// IsEncryptedLayerMediaType reports whether mediaType names a layer in the
// ocicrypt encrypted-layer format.
func IsEncryptedLayerMediaType(mediaType string) bool {
	return strings.HasSuffix(mediaType, encryptedLayerSuffix)
}

// checkLayersEncrypted refuses a manifest that lists a layer whose media
// type is not an encrypted-layer media type, when the registry requires
// encrypted layers. It reads only the layer media types: the layers
// themselves and their annotations are never inspected. An index lists no
// layers and passes.
func (r *Registry) checkLayersEncrypted(ref string, manifest *ImageManifest) error {
	if !r.config.RequireEncryptedLayers || manifest == nil {
		return nil
	}
	for _, layer := range manifest.Layers {
		if !IsEncryptedLayerMediaType(layer.MediaType) {
			return InvalidManifestError{
				Reference: ref,
				Reason:    "layer " + layer.Digest + " has media type " + layer.MediaType + ", not an encrypted-layer media type, and this registry requires encrypted layers",
			}
		}
	}
	return nil
}
