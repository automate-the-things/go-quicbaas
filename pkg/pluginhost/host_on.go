//go:build quicbaas_plugin_host

package pluginhost

import (
	"io"

	"github.com/jeremyhahn/go-quicbaas/pkg/pluginhost/internal/host"
)

// Compiled is true: this build carries the `quicbaas_plugin_host` build tag.
const Compiled = true

// open starts the host.
func open(place Place) (io.Closer, error) {
	return host.New(string(place)), nil
}
