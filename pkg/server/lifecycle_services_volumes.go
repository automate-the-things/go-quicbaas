package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/jeremyhahn/go-quicbaas/pkg/container"
	"github.com/jeremyhahn/go-quicbaas/pkg/fleet"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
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

// wrapServiceVolumes wraps the service engine in the volume runtime; tests
// replace it.
var wrapServiceVolumes = fleet.WrapVolumeRuntime

// serviceVolumeEngine returns the engine the node's service launcher runs
// on: engine itself, and no closer, when cfg names no volume provider (a
// service that declares a volume is then refused by ContainerSpec.Validate);
// otherwise engine wrapped in an orchestration.VolumeRuntime, which attaches
// a launch's volumes, releases them on a failed launch and on a halt by the
// container's name, and the closer that releases its locks.
//
// The staging dir is cfg.StagingDir, which must be absolute, or
// <dataDir>/services/volumes. No work dir is passed: service containers do
// not carry the quicbaas.owner label, since a fleet daemon's sweep removes
// containers by it. Service containers run detached and outlive the server,
// so the volumes a restarted runtime recovers are adopted under the
// containers that hold them (AdoptRecovered), never released under them.
func serviceVolumeEngine(engine serviceContainers, cfg fleet.VolumeConfig, dataDir string) (serviceContainers, io.Closer, error) {
	if !cfg.Enabled() {
		return engine, nil, nil
	}
	runtime, ok := engine.(container.ContainerRuntime)
	if !ok {
		return nil, nil, fmt.Errorf("service volumes: the container engine %T cannot attach volumes", engine)
	}
	switch {
	case cfg.StagingDir == "":
		if dataDir == "" {
			return nil, nil, errors.New("service volumes: no staging dir and no data dir")
		}
		abs, err := filepath.Abs(filepath.Join(dataDir, "services", "volumes"))
		if err != nil {
			return nil, nil, fmt.Errorf("service volumes: staging dir: %w", err)
		}
		cfg.StagingDir = abs
	case !filepath.IsAbs(cfg.StagingDir):
		return nil, nil, fmt.Errorf("service volumes: staging dir %q is not absolute", cfg.StagingDir)
	}
	wrapped, err := wrapServiceVolumes(cfg, "", runtime)
	if err != nil {
		return nil, nil, fmt.Errorf("service volumes: %w", err)
	}
	volumes, ok := container.RuntimeAs[*orchestration.VolumeRuntime](wrapped)
	if !ok {
		return nil, nil, fmt.Errorf("service volumes: provider %q gave no volume runtime", cfg.Provider)
	}
	volumes.AdoptRecovered()
	return &serviceVolumeContainers{ContainerRuntime: wrapped, exits: engine}, volumes, nil
}

// serviceVolumeContainers is the service engine wrapped in the volume
// runtime. It answers ExitCode, which container.ContainerRuntime does not
// carry, from the engine it wraps.
type serviceVolumeContainers struct {
	container.ContainerRuntime
	exits serviceContainers
}

// ExitCode answers the inner engine's exit code for the container.
func (c *serviceVolumeContainers) ExitCode(ctx context.Context, containerID string) (int, bool, error) {
	return c.exits.ExitCode(ctx, containerID)
}

// Unwrap returns the volume runtime, so container.ResolvesConfig and
// container.RuntimeAs see through the adapter to the engine.
func (c *serviceVolumeContainers) Unwrap() container.ContainerRuntime {
	return c.ContainerRuntime
}

// closeServiceVolumes releases the service volume runtime's locks. The
// service containers and their volumes stay as they are: a restarted server
// adopts them.
func (s *Server) closeServiceVolumes() error {
	if s.serviceVolumes == nil {
		return nil
	}
	err := s.serviceVolumes.Close()
	s.serviceVolumes = nil
	if err != nil {
		return fmt.Errorf("close service volumes: %w", err)
	}
	return nil
}
