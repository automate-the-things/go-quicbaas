package serviceplane

import (
	"errors"
	"fmt"
)

// Sentinels for errors.Is. Every error the package returns wraps one of them.
var (
	// ErrInvalidManifest marks a manifest that fails validation.
	ErrInvalidManifest = errors.New("serviceplane: invalid manifest")
	// ErrBrokerClass marks a broker-class manifest, refused until the broker
	// grants exist.
	ErrBrokerClass = errors.New("serviceplane: the broker privilege class is reserved for the broker tenants")
	// ErrSandboxProvider marks a confidential-vm unit on a node with no
	// sandbox provider for it, or on a plane whose launcher does not enforce
	// the class (IsolationEnforcer): it is refused, and never run as a node
	// unit. The aliases kata-qemu-snp and kata-qemu-tdx are not a platform
	// requirement: this error does not report a unit whose alias names
	// another platform than the node's.
	ErrSandboxProvider = errors.New("serviceplane: no sandbox provider for the confidential-vm isolation class on this node")
	// ErrSignature marks a manifest whose signature does not verify.
	ErrSignature = errors.New("serviceplane: manifest signature does not verify")
	// ErrNotFound marks a service that is not deployed.
	ErrNotFound = errors.New("serviceplane: service not found")
	// ErrExists marks a deploy of a name that is already deployed.
	ErrExists = errors.New("serviceplane: service already deployed")
	// ErrConflict marks a write that lost the store's arbitration.
	ErrConflict = errors.New("serviceplane: concurrent write to the service")
	// ErrTransition marks a verb that is not legal in the service's state.
	ErrTransition = errors.New("serviceplane: verb not allowed in this state")
	// ErrGrant marks a grant or revoke that failed.
	ErrGrant = errors.New("serviceplane: grant failed")
	// ErrPlacement marks a deploy the placement engine placed on no node,
	// or an undeploy whose placement could not be released.
	ErrPlacement = errors.New("serviceplane: placement failed")
	// ErrLaunch marks a launcher call that failed.
	ErrLaunch = errors.New("serviceplane: launcher failed")
	// ErrStore marks a store read or write that failed.
	ErrStore = errors.New("serviceplane: store unavailable")
	// ErrConfig marks a Plane or Store built without a required part.
	ErrConfig = errors.New("serviceplane: incomplete configuration")
	// ErrTenant marks a verified manifest whose tenant is not the one the
	// caller acts in, or a verb called with no tenant.
	ErrTenant = errors.New("serviceplane: manifest is for another tenant")
	// ErrFenced marks a slot change asked under a rollout claim that a
	// newer claim superseded.
	ErrFenced = errors.New("serviceplane: a newer rollout claim fences this one")
	// ErrRollout marks a redeploy whose rollout did not complete: it was
	// refused, rolled back, or its rollback failed.
	ErrRollout = errors.New("serviceplane: the rollout did not complete")
	// ErrLeftToExpire marks a revoke of a credential whose issuer is not
	// reachable from this node: the credential is not revoked anywhere (never
	// at another CA) and is left to expire. Undeploy and a renewal treat it as
	// settled: the grant is dropped from the record, or the renewed
	// credential kept, and the prior one runs out on its own.
	ErrLeftToExpire = errors.New("serviceplane: the credential's issuer is not reachable from this node; it is not revoked anywhere and is left to expire")
)

// The job sentinels classify a jobError inside the package; the plane
// answers its callers with them translated.
var (
	// errJobNotFound marks a job that is not deployed.
	errJobNotFound = errors.New("serviceplane: job not found")
	// errJobExists marks a deploy of a job name that is already deployed.
	errJobExists = errors.New("serviceplane: job already deployed")
	// errRunNotFound marks a run the job has no record of.
	errRunNotFound = errors.New("serviceplane: job run not found")
	// errRunExists marks the opening of a run whose id is already taken.
	errRunExists = errors.New("serviceplane: job run already exists")
)

// ManifestError names the manifest field that failed validation.
type ManifestError struct {
	Field  string
	Reason string
}

func (e *ManifestError) Error() string {
	return fmt.Sprintf("serviceplane: invalid manifest: %s: %s", e.Field, e.Reason)
}

// Unwrap returns ErrInvalidManifest.
func (e *ManifestError) Unwrap() error { return ErrInvalidManifest }

// ConfigRefError names the manifest field of an environment variable or a
// volume that references a parameter or a secret, and why it was refused.
// It is an invalid manifest: errors.Is(err, ErrInvalidManifest) holds.
type ConfigRefError struct {
	// Field is the refused field's path in the manifest, for example
	// env[2].valueFrom.secretRef.path or volumes[0].parameters.path.
	Field  string
	Reason string
}

func (e *ConfigRefError) Error() string {
	return fmt.Sprintf("serviceplane: invalid manifest: config reference %s: %s", e.Field, e.Reason)
}

// Unwrap returns ErrInvalidManifest.
func (e *ConfigRefError) Unwrap() error { return ErrInvalidManifest }

// ProbeError names the manifest field of a container's probe that failed
// validation, and why it was refused. It is an invalid manifest:
// errors.Is(err, ErrInvalidManifest) holds.
type ProbeError struct {
	// Field is the refused field's path in the manifest, for example
	// containers[1].livenessProbe.httpGet.port.
	Field  string
	Reason string
}

func (e *ProbeError) Error() string {
	return fmt.Sprintf("serviceplane: invalid manifest: probe %s: %s", e.Field, e.Reason)
}

// Unwrap returns ErrInvalidManifest.
func (e *ProbeError) Unwrap() error { return ErrInvalidManifest }

// SignatureError says why a signed manifest was refused.
type SignatureError struct {
	KeyID  string
	Reason string
}

func (e *SignatureError) Error() string {
	return fmt.Sprintf("serviceplane: manifest signature by key %q refused: %s", e.KeyID, e.Reason)
}

// Unwrap returns ErrSignature.
func (e *SignatureError) Unwrap() error { return ErrSignature }

// TransitionError names the verb refused and the state that refused it.
type TransitionError struct {
	Verb  Verb
	State State
}

func (e *TransitionError) Error() string {
	return fmt.Sprintf("serviceplane: %s is not allowed while the service is %s", e.Verb, e.State)
}

// Unwrap returns ErrTransition.
func (e *TransitionError) Unwrap() error { return ErrTransition }

// UnitInitFailedError reports an init container of a unit that exited with
// a code other than zero: the launch stops there, the instance's sandbox is
// removed and no later container of the unit starts. It is a launch failure:
// errors.Is(err, ErrLaunch) holds.
type UnitInitFailedError struct {
	Tenant    string
	Name      string
	Container string
	ExitCode  int
}

func (e *UnitInitFailedError) Error() string {
	return fmt.Sprintf("serviceplane: init container %q of %s/%s exited with code %d", e.Container, e.Tenant, e.Name, e.ExitCode)
}

// Unwrap returns ErrLaunch.
func (e *UnitInitFailedError) Unwrap() error { return ErrLaunch }

// ServiceError carries the tenant and name a verb acted on, the sentinel that
// classifies the failure and the cause below it.
type ServiceError struct {
	Op       string
	Tenant   string
	Name     string
	Sentinel error
	Cause    error
}

func (e *ServiceError) Error() string {
	msg := fmt.Sprintf("%s: %s %s/%s", e.Sentinel, e.Op, e.Tenant, e.Name)
	if e.Cause != nil {
		msg += ": " + e.Cause.Error()
	}
	return msg
}

// Unwrap returns the sentinel and the cause, so errors.Is matches either.
func (e *ServiceError) Unwrap() []error {
	if e.Cause == nil {
		return []error{e.Sentinel}
	}
	return []error{e.Sentinel, e.Cause}
}

// jobError carries the tenant, job and run a job verb or store call acted
// on, the sentinel that classifies the failure and the cause below it. Run
// is empty for a call on the job itself.
type jobError struct {
	Op       string
	Tenant   string
	Name     string
	Run      string
	Sentinel error
	Cause    error
}

func (e *jobError) Error() string {
	msg := fmt.Sprintf("%s: %s job %s/%s", e.Sentinel, e.Op, e.Tenant, e.Name)
	if e.Run != "" {
		msg += " run " + e.Run
	}
	if e.Cause != nil {
		msg += ": " + e.Cause.Error()
	}
	return msg
}

// Unwrap returns the sentinel and the cause, so errors.Is matches either.
func (e *jobError) Unwrap() []error {
	if e.Cause == nil {
		return []error{e.Sentinel}
	}
	return []error{e.Sentinel, e.Cause}
}
