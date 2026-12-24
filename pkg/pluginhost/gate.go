// Package pluginhost is the host for sandboxed plugins, one package linked
// into quicbaasd and into the node agent (SPEC row plugin-host,
// docs/plugin-host/engineering.md).
//
// The host compiles only under the build tag `quicbaas_plugin_host` and is off
// in configuration by default. This package itself is the gate and is in every
// build: the configuration both binaries read, the typed error of a build
// without the host, and Open. All the host's own code, the plugin channel
// included, lives in the packages beneath this one, every file of which
// carries the tag; host_on.go is the only file that imports them. A build
// without the tag therefore links none of it (tag_scope_test.go and the
// plugin-host integration suite enforce both).
package pluginhost

import (
	"errors"
	"fmt"
	"io"
)

// BuildTag is the build tag that compiles the host.
const BuildTag = "quicbaas_plugin_host"

// ErrNotBuilt is the sentinel every *NotBuiltError matches with errors.Is.
var ErrNotBuilt = errors.New("pluginhost: host not compiled into this build")

// NotBuiltError reports a host turned on in a build compiled without BuildTag.
type NotBuiltError struct{}

// Error names what is absent and how to build it in.
func (e *NotBuiltError) Error() string {
	return fmt.Sprintf("pluginhost: the plugin host is turned on but is not compiled into this build; turn it off, or rebuild with -tags %s (e.g. make build GO_BUILD_TAGS=%s)",
		BuildTag, BuildTag)
}

// Is matches ErrNotBuilt.
func (e *NotBuiltError) Is(target error) bool {
	return target == ErrNotBuilt
}

// UnknownPlaceError refuses a Place that is neither Member nor Node.
type UnknownPlaceError struct {
	// Place is the value that was given.
	Place Place
}

// Error names the refused place.
func (e *UnknownPlaceError) Error() string {
	return fmt.Sprintf("pluginhost: unknown place %q (want %q or %q)", string(e.Place), string(Member), string(Node))
}

// Place says which binary the host runs in.
type Place string

const (
	// Member is a control-plane member: quicbaasd.
	Member Place = "member"
	// Node is a node of the fleet: the node agent, `quicbaas fleet serve`.
	Node Place = "node"
)

// Config is the host's configuration, the `plugin_host` block of quicbaasd and
// of the node agent. The zero value is off.
type Config struct {
	// Enabled turns the host on. False, the default, runs no host code. True
	// is refused at start by a build without BuildTag.
	Enabled bool `mapstructure:"enabled" json:"enabled,omitempty" yaml:"enabled,omitempty"`
}

// Validate refuses a configuration this build cannot serve: the host turned on
// in a build without BuildTag is a *NotBuiltError.
func (c Config) Validate() error {
	if c.Enabled && !Compiled {
		return &NotBuiltError{}
	}
	return nil
}

// Host is the plugin host of this process, on or off.
type Host struct {
	// running is nil when the host is off.
	running io.Closer
}

// Open starts the host cfg describes in place. A host that is off is returned
// as a Host whose On is false and whose Close does nothing. The caller closes
// the Host it got.
func Open(cfg Config, place Place) (*Host, error) {
	if place != Member && place != Node {
		return nil, &UnknownPlaceError{Place: place}
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if !cfg.Enabled {
		return &Host{}, nil
	}
	running, err := open(place)
	if err != nil {
		return nil, err
	}
	return &Host{running: running}, nil
}

// On reports whether the host runs.
func (h *Host) On() bool {
	return h.running != nil
}

// Close stops the host.
func (h *Host) Close() error {
	if h.running == nil {
		return nil
	}
	return h.running.Close()
}
