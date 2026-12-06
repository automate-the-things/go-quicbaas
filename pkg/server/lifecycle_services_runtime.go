package server

import (
	"context"
	"crypto"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/logger"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
)

// errServicesConfig reports a services block the node cannot build a
// service plane from. Start fails on it: a node told to run services that
// cannot verify their manifests runs none.
var errServicesConfig = errors.New("services config")

// serviceContainers is the part of a container engine the service-plane
// launcher uses.
type serviceContainers interface {
	Pull(ctx context.Context, image string) error
	Run(ctx context.Context, spec *orchestration.ContainerSpec) (string, error)
	Stop(ctx context.Context, containerID string) error
	Remove(ctx context.Context, containerID string) error
}

// newServiceContainers builds the engine the configured launcher runs
// services on. Tests replace it with a fake; production detects docker or
// podman.
var newServiceContainers = func(log interfaces.Logger) (serviceContainers, error) {
	return orchestration.NewExecContainerRuntime(log)
}

// configuredServicePlaneRuntime builds the service-plane runtime from the
// node's services config. It returns nil when services are not enabled. No
// Appraiser is configured, so the rollout controller is not built and a
// release redeploy stays refused until one exists.
func (s *Server) configuredServicePlaneRuntime() (*service.ServicePlaneRuntime, error) {
	if s.config == nil || !s.config.Services.Enabled {
		return nil, nil
	}
	cfg := s.config.Services
	keyring, err := loadManifestKeyring(cfg.ManifestKeys)
	if err != nil {
		return nil, err
	}
	engine, err := newServiceContainers(logger.NewAdapter(s.logger))
	if err != nil {
		return nil, fmt.Errorf("%w: no container engine for services: %w", errServicesConfig, err)
	}
	return &service.ServicePlaneRuntime{
		Launcher: &containerLauncher{engine: engine},
		Verifier: keyring,
		Domain:   cfg.Domain,
	}, nil
}

// loadManifestKeyring reads each PEM public key file into a Keyring. A key
// that does not load is an error, and so is an empty set.
func loadManifestKeyring(files map[string]string) (serviceplane.Keyring, error) {
	if len(files) == 0 {
		return nil, fmt.Errorf("%w: services.manifest_keys names no key", errServicesConfig)
	}
	keyring := make(serviceplane.Keyring, len(files))
	for id, path := range files {
		if id == "" {
			return nil, fmt.Errorf("%w: services.manifest_keys has an empty key id", errServicesConfig)
		}
		pub, err := readPublicKeyPEM(path)
		if err != nil {
			return nil, fmt.Errorf("%w: manifest key %q: %w", errServicesConfig, id, err)
		}
		keyring[id] = pub
	}
	return keyring, nil
}

func readPublicKeyPEM(path string) (crypto.PublicKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, errors.New("no PEM block")
	}
	return x509.ParsePKIXPublicKey(block.Bytes)
}

// containerLauncher is a serviceplane.Launcher over a container engine: one
// container per service instance, named from tenant, name and slot.
type containerLauncher struct {
	engine serviceContainers
}

// serviceContainerName names the container of one service instance. The
// instance Deploy launched has no slot and is named "live". Tenants and
// names may hold hyphens, so the pair is hashed with a separator neither
// can contain: two services never share a container name.
func serviceContainerName(svc *serviceplane.Service) string {
	slot := svc.Slot
	if slot == "" {
		slot = "live"
	}
	sum := sha256.Sum256([]byte(svc.Tenant + "\x00" + svc.Name))
	return "qbsvc-" + hex.EncodeToString(sum[:12]) + "-" + slot
}

// Launch pulls the manifest's image by digest and runs it. A container
// left over under the same name is removed first, so a relaunch replaces it.
func (l *containerLauncher) Launch(ctx context.Context, svc *serviceplane.Service) error {
	m := svc.Manifest
	image := m.Image.Reference + "@" + m.Image.Digest
	if err := l.engine.Pull(ctx, image); err != nil {
		return err
	}
	name := serviceContainerName(svc)
	if err := ignoreContainerNotFound(l.engine.Remove(ctx, name)); err != nil {
		return err
	}
	ports := make([]string, 0, len(m.Ports))
	for _, p := range m.Ports {
		port := strconv.Itoa(int(p.Port))
		mapping := port + ":" + port
		if proto := strings.ToLower(p.Protocol); proto != "" && proto != "tcp" {
			mapping += "/" + proto
		}
		ports = append(ports, mapping)
	}
	sort.Strings(ports)
	_, err := l.engine.Run(ctx, &orchestration.ContainerSpec{
		Name:        name,
		Image:       m.Image.Reference,
		ImageDigest: m.Image.Digest,
		Ports:       ports,
		MemoryBytes: m.Resources.MemoryBytes,
		Labels: map[string]string{
			"quicbaas.service.tenant": svc.Tenant,
			"quicbaas.service.name":   svc.Name,
			"quicbaas.service.slot":   svc.Slot,
		},
	})
	return err
}

// Halt stops and removes the instance's container. A container that is
// already gone is halted.
func (l *containerLauncher) Halt(ctx context.Context, svc *serviceplane.Service) error {
	name := serviceContainerName(svc)
	if err := ignoreContainerNotFound(l.engine.Stop(ctx, name)); err != nil {
		return err
	}
	return ignoreContainerNotFound(l.engine.Remove(ctx, name))
}

func ignoreContainerNotFound(err error) error {
	if errors.Is(err, orchestration.ErrContainerNotFound) {
		return nil
	}
	return err
}
