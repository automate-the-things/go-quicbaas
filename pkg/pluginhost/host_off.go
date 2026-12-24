//go:build !quicbaas_plugin_host

package pluginhost

import "io"

// Compiled is false: this build lacks the `quicbaas_plugin_host` build tag
// (the default), so it links no host code and a host turned on is refused.
const Compiled = false

// open refuses: there is no host in this build.
func open(Place) (io.Closer, error) {
	return nil, &NotBuiltError{}
}
