//go:build quicbaas_plugin_host

// Package host is the running plugin host. Every file here and in any package
// added beneath pkg/pluginhost carries the build tag `quicbaas_plugin_host`,
// so a build without it links nothing of the host.
//
// The host opens no channel yet: the channel is the next slice of
// docs/plans/3557.md. Until then a host that is on holds no resource.
package host

// Host is one process's running plugin host.
type Host struct {
	place string
}

// New returns the host running in place, "member" or "node".
func New(place string) *Host {
	return &Host{place: place}
}

// Place returns where the host runs.
func (h *Host) Place() string {
	return h.place
}

// Close stops the host. It may be called more than once.
func (h *Host) Close() error {
	return nil
}
