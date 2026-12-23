package server

import (
	"crypto/sha256"
	"encoding/hex"
)

// serviceVolumeName names the volume claim of one manifest volume of a
// service. A claim name selects the backing volume on the host, so it is
// scoped by tenant, service and volume, and not by slot: a relaunch or a
// redeploy finds the same data, and two services that both declare "data"
// never name one volume. Tenants and names may hold hyphens, so the triple is
// hashed with a separator none can contain. The name is 38 characters of
// a-z, 0-9 and hyphen, which every volume provider accepts.
func serviceVolumeName(tenant, service, volume string) string {
	sum := sha256.Sum256([]byte(tenant + "\x00" + service + "\x00" + volume))
	return "qbsvc-" + hex.EncodeToString(sum[:16])
}
