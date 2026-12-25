package server

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
)

// serviceExits is the exit-code call of serviceContainers, which
// orchestration.ContainerRuntime, and so the measuring runtime, lacks.
type serviceExits interface {
	ExitCode(ctx context.Context, containerID string) (code int, exited bool, err error)
}

// serviceMeasurer is an engine that measures each container start. Launch
// has it put the measured tier on the instance's base spec, which every
// container's spec copies.
type serviceMeasurer interface {
	requireMeasured(svc *serviceplane.Service, spec *orchestration.ContainerSpec) error
}

// joinSandboxKey carries, in a launch's context, the sandbox the container
// joins, from measuredSandboxes.RunInSandbox through the measuring
// runtime's Run to its base, sandboxJoiner.
type joinSandboxKey struct{}

// sandboxJoiner is the base a measuring runtime runs containers on when the
// host's runtime has sandboxes: a Run whose context names a sandbox starts
// the container in it, and any other call is the host runtime's own.
type sandboxJoiner struct {
	orchestration.ContainerRuntime
	sandboxes serviceSandboxes
}

// Unwrap answers the host's runtime (orchestration.RuntimeUnwrapper).
func (j *sandboxJoiner) Unwrap() orchestration.ContainerRuntime { return j.ContainerRuntime }

// Run starts the container, in the sandbox its context names if any.
func (j *sandboxJoiner) Run(ctx context.Context, spec *orchestration.ContainerSpec) (string, error) {
	if sandboxID, ok := ctx.Value(joinSandboxKey{}).(string); ok {
		return j.sandboxes.RunInSandbox(ctx, sandboxID, spec)
	}
	return j.ContainerRuntime.Run(ctx, spec)
}

// measuredContainers is the launcher's engine on a node with measured
// launch (WithMeasuredLaunch): every container starts through the service's
// one orchestration.TPMAttestingRuntime, which extends the launch register
// and appends the log entry before the start, and starts nothing when the
// measurement fails.
type measuredContainers struct {
	// runtime answers the measuring runtime. It is resolved per call: the
	// service that builds it is built after the service plane.
	runtime func() *orchestration.TPMAttestingRuntime
	exits   serviceExits
	// references names the reference values of a service whose release
	// names none (service.MeasuredLaunchConfig.ReferenceValues).
	references string

	// ids maps the name of each container started here to its ID. The
	// measuring runtime files a launch under the ID, and the launcher
	// removes a halted instance's containers by name.
	mu  sync.Mutex
	ids map[string]string
}

// measuredSandboxes is measuredContainers on a runtime that has sandboxes.
type measuredSandboxes struct {
	*measuredContainers
	serviceSandboxes
}

// RunInSandbox starts a container joined to the sandbox as one measured
// launch.
func (e *measuredSandboxes) RunInSandbox(ctx context.Context, sandboxID string, spec *orchestration.ContainerSpec) (string, error) {
	return e.Run(context.WithValue(ctx, joinSandboxKey{}, sandboxID), spec)
}

// newMeasuredContainers answers the engine that starts services through the
// measuring runtime the service builds from cfg. When cfg.Runtime has
// sandboxes it is replaced in cfg by a sandboxJoiner over it, so cfg must be
// handed to the service builder afterwards. A nil cfg.Runtime is the host's
// Docker or Podman, whose exit codes engine answers.
func newMeasuredContainers(cfg *service.MeasuredLaunchConfig, engine func() (serviceContainers, error),
	runtime func() *orchestration.TPMAttestingRuntime) (serviceContainers, error) {
	e := &measuredContainers{runtime: runtime, references: cfg.ReferenceValues, ids: map[string]string{}}
	if cfg.Runtime == nil {
		host, err := engine()
		if err != nil {
			return nil, err
		}
		e.exits = host
		return e, nil
	}
	exits, ok := orchestration.RuntimeAs[serviceExits](cfg.Runtime)
	if !ok {
		return nil, errors.New("the measured-launch runtime reports no container exit codes")
	}
	e.exits = exits
	// A server started again finds the joiner it installed before.
	joiner, ok := cfg.Runtime.(*sandboxJoiner)
	if !ok {
		sandboxes, ok := cfg.Runtime.(serviceSandboxes)
		if !ok {
			return e, nil
		}
		joiner = &sandboxJoiner{ContainerRuntime: cfg.Runtime, sandboxes: sandboxes}
		cfg.Runtime = joiner
	}
	return &measuredSandboxes{measuredContainers: e, serviceSandboxes: joiner.sandboxes}, nil
}

// measuring answers the measuring runtime, or refuses: a node configured to
// measure its launches never starts a container without it.
func (e *measuredContainers) measuring() (*orchestration.TPMAttestingRuntime, error) {
	if e.runtime != nil {
		if rt := e.runtime(); rt != nil {
			return rt, nil
		}
	}
	return nil, fmt.Errorf("%w: the measured-launch runtime is not available", errServiceUnenforceable)
}

// ResolvesConfigAfterMeasure reports that the measuring runtime resolves a
// spec's configuration references itself (orchestration.ConfigResolvingRuntime).
func (e *measuredContainers) ResolvesConfigAfterMeasure() bool { return true }

// requireMeasured asks for the measured tier on spec, labelled with the
// service's name and appraised against the one set of reference values its
// release names, or the node's when it names none. With neither, or with
// more than one, the launch is refused.
func (e *measuredContainers) requireMeasured(svc *serviceplane.Service, spec *orchestration.ContainerSpec) error {
	if _, err := e.measuring(); err != nil {
		return err
	}
	references := e.references
	if svc.Release != nil && len(svc.Release.ReferenceValues) > 0 {
		if n := len(svc.Release.ReferenceValues); n != 1 {
			return fmt.Errorf("%w: the release names %d sets of reference values; a measured launch is appraised against one", errServiceUnenforceable, n)
		}
		references = svc.Release.ReferenceValues[0]
	}
	if references == "" {
		return fmt.Errorf("%w: neither the release nor the node names the reference values of a measured launch", errServiceUnenforceable)
	}
	spec.TrustLevel = orchestration.TrustLevelMeasured
	spec.TrustLabel = svc.Name
	spec.ReferenceValues = references
	return nil
}

// Pull pulls the image.
func (e *measuredContainers) Pull(ctx context.Context, image string) error {
	rt, err := e.measuring()
	if err != nil {
		return err
	}
	return rt.Pull(ctx, image)
}

// Run starts the container as one measured launch.
func (e *measuredContainers) Run(ctx context.Context, spec *orchestration.ContainerSpec) (string, error) {
	rt, err := e.measuring()
	if err != nil {
		return "", err
	}
	id, err := rt.Run(ctx, spec)
	if err == nil && id != "" && spec.Name != "" {
		e.mu.Lock()
		e.ids[spec.Name] = id
		e.mu.Unlock()
	}
	return id, err
}

// Stop stops the container.
func (e *measuredContainers) Stop(ctx context.Context, containerID string) error {
	rt, err := e.measuring()
	if err != nil {
		return err
	}
	return rt.Stop(ctx, containerID)
}

// Remove removes the container, named by its ID or its name, and has the
// measuring runtime forget its launch. A name started here is removed by
// its ID first; the name is then removed only when that ID was gone, since
// another container may hold it.
func (e *measuredContainers) Remove(ctx context.Context, container string) error {
	rt, err := e.measuring()
	if err != nil {
		return err
	}
	e.mu.Lock()
	id, named := e.ids[container]
	e.mu.Unlock()
	if !named {
		id = container
	}
	err = rt.Remove(ctx, id)
	if ignoreContainerNotFound(err) != nil {
		return err
	}
	e.mu.Lock()
	for name, held := range e.ids {
		if held == id {
			delete(e.ids, name)
		}
	}
	e.mu.Unlock()
	if err != nil && id != container {
		return rt.Remove(ctx, container)
	}
	return err
}

// IsRunning reports whether the container runs.
func (e *measuredContainers) IsRunning(ctx context.Context, containerID string) (bool, error) {
	rt, err := e.measuring()
	if err != nil {
		return false, err
	}
	return rt.IsRunning(ctx, containerID)
}

// Exec runs a command in the running container. It is not a launch, so
// nothing is measured.
func (e *measuredContainers) Exec(ctx context.Context, containerID string, spec *orchestration.ExecSpec) (*orchestration.ExecResult, error) {
	rt, err := e.measuring()
	if err != nil {
		return nil, err
	}
	return rt.Exec(ctx, containerID, spec)
}

// ExitCode reports the container's exit code once it has exited.
func (e *measuredContainers) ExitCode(ctx context.Context, containerID string) (int, bool, error) {
	return e.exits.ExitCode(ctx, containerID)
}
