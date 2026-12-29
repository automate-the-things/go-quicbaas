package orchestration

import (
	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// ContainerDevices returns the device passthrough for the raw volumes among
// vols: each attached device node appears at its claim's Target, read-only
// ("r") when the claim is.
func ContainerDevices(vols []AttachedVolume) []container.ContainerDevice {
	var out []container.ContainerDevice
	for _, v := range vols {
		if v.Claim.FSType != "" || v.DevicePath == "" {
			continue
		}
		perms := "rw"
		if v.Claim.ReadOnly {
			perms = "r"
		}
		out = append(out, container.ContainerDevice{HostPath: v.DevicePath, ContainerPath: v.Claim.Target, Permissions: perms})
	}
	return out
}
