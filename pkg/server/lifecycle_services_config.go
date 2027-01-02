package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/auth"
	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// The permission a service's role must hold for the launcher to read a
// parameter it references: the one the parameters read route requires of
// any caller, and no rule may deny it on the parameter's path.
//
// The path is asked as the resource "parameters:<path>", the form the
// parameter store's policies name it in, once with the read route's action
// "read" and once with the store's own "parameter:read": a policy may write
// a rule on the path with either, so a deny of either refuses. With no ABAC
// rule on the path, RBAC decides, and it matches a permission's resource
// exactly: a role that holds the plain parameters read permission, already
// asked, is answered a *qrdbsdk.PermissionDeniedError for the path. That
// answer means no rule names the path, and the plain permission covers
// every path, so it is not a refusal. An ABAC deny, and any other error,
// refuses.
const (
	serviceConfigResource     = "parameters"
	serviceConfigAction       = "read"
	serviceConfigPathResource = serviceConfigResource + ":"
	serviceConfigPathAction   = "parameter:read"
)

// serviceParameterReader reads one parameter in the tenant the context
// carries. service.ParameterStoreService satisfies it.
type serviceParameterReader interface {
	GetParameter(ctx context.Context, req *interfaces.GetParameterRequest) (*interfaces.GetParameterResponse, error)
}

// ConfigUnresolvedError reports a configuration reference of a service the
// launcher could not resolve. The launch fails with it and nothing starts.
// It matches orchestration.ErrConfigUnresolved.
type ConfigUnresolvedError struct {
	Tenant  string
	Service string
	Source  string
	Path    string
	Err     error
}

// Error implements the error interface.
func (e *ConfigUnresolvedError) Error() string {
	return fmt.Sprintf("service %s/%s: %s %q not resolved: %v", e.Tenant, e.Service, e.Source, e.Path, e.Err)
}

// Unwrap answers orchestration.ErrConfigUnresolved and the cause.
func (e *ConfigUnresolvedError) Unwrap() []error {
	return []error{orchestration.ErrConfigUnresolved, e.Err}
}

// serviceConfig is one launch's configuration delivery: the references the
// spec carries, resolved by ResolveConfig after the launch is measured, and
// what each resolved to, kind, path and version, never a value.
type serviceConfig struct {
	launcher *containerLauncher
	svc      *serviceplane.Service
	// dir is the instance's private directory parameter files are written
	// under, one subdirectory per mounted reference.
	dir      string
	resolved []serviceplane.ConfigResolution
}

// configDir is the host directory an instance's parameter files are
// written under.
func (l *containerLauncher) configDir(svc *serviceplane.Service) string {
	return filepath.Join(l.configRoot, serviceInstanceName(svc))
}

// referencesParameters reports whether m takes any value from the parameter
// store, as an environment variable or as a volume.
func referencesParameters(m *serviceplane.Manifest) bool {
	for _, e := range m.Env {
		if e.ValueFrom != nil && e.ValueFrom.ParameterRef != nil {
			return true
		}
	}
	for _, v := range m.Volumes {
		if v.Parameters != nil {
			return true
		}
	}
	return false
}

// deliverConfig carries the manifest's environment and parameter volumes
// onto the spec: literal values into its environment, parameter references
// as configuration references the runtime resolves after it measures the
// launch. Secret references were refused by applyServiceIsolation.
func (l *containerLauncher) deliverConfig(svc *serviceplane.Service, spec *orchestration.ContainerSpec) (*serviceConfig, error) {
	cfg := &serviceConfig{launcher: l, svc: svc}
	m := &svc.Manifest
	var refs []orchestration.ContainerConfigRef
	for _, e := range m.Env {
		if _, taken := spec.Env[e.Name]; taken {
			return nil, fmt.Errorf("%w: environment variable %q is set by the platform", errServiceUnenforceable, e.Name)
		}
		switch {
		case e.ValueFrom == nil && e.Value != nil:
			if spec.Env == nil {
				spec.Env = map[string]string{}
			}
			spec.Env[e.Name] = *e.Value
		case e.ValueFrom != nil && e.ValueFrom.ParameterRef != nil && e.ValueFrom.SecretRef == nil:
			refs = append(refs, orchestration.ContainerConfigRef{
				Source: orchestration.ConfigSourceParameter,
				Path:   e.ValueFrom.ParameterRef.Path,
				Env:    e.Name,
			})
		default:
			return nil, fmt.Errorf("%w: environment variable %q has no value this node can deliver", errServiceUnenforceable, e.Name)
		}
	}
	for _, v := range m.Volumes {
		if v.Parameters == nil {
			continue
		}
		refs = append(refs, orchestration.ContainerConfigRef{
			Source:    orchestration.ConfigSourceParameter,
			Path:      v.Parameters.Path,
			MountPath: v.MountPath,
		})
	}
	if len(refs) == 0 {
		return cfg, nil
	}
	if l.configRoot == "" {
		return nil, fmt.Errorf("%w: no directory to deliver the service configuration in", errServiceUnenforceable)
	}
	cfg.dir = l.configDir(svc)
	spec.ConfigRefs = refs
	spec.ConfigResolver = cfg
	return cfg, nil
}

// ResolveConfig resolves each reference in the service's own tenant, as
// the principal the service's role is bound to: the role must hold the
// parameters read permission and no rule may deny it on the parameter's
// path (go-qrdb's PDP decides both), and the value is
// read from the tenant's parameter store. An environment reference
// answers the value; a volume reference writes it, read-only, as one file
// named by the parameter path's last segment into a private directory
// mounted read-only at the volume's mount path. Any reference that does
// not resolve fails the whole launch and removes what was written.
func (c *serviceConfig) ResolveConfig(ctx context.Context, refs []orchestration.ContainerConfigRef) (*orchestration.ResolvedConfig, error) {
	c.resolved = nil
	resolved, err := c.resolve(ctx, refs)
	if err != nil {
		c.resolved = nil
		return nil, errors.Join(err, c.cleanup())
	}
	return resolved, nil
}

func (c *serviceConfig) resolve(ctx context.Context, refs []orchestration.ContainerConfigRef) (*orchestration.ResolvedConfig, error) {
	if len(refs) == 0 {
		return &orchestration.ResolvedConfig{}, nil
	}
	reader, readerErr := c.reader()
	var subject *iam.Subject
	subjectErr := readerErr
	if subjectErr == nil {
		subject, subjectErr = c.subject()
	}
	if err := c.cleanup(); err != nil {
		return nil, err
	}
	out := &orchestration.ResolvedConfig{Env: map[string]string{}}
	// The node reads for the service it launches: no user is behind the call,
	// and the service's own subject is checked before each read.
	tenantCtx := auth.NewSystemContext(tenantctx.WithTenant(ctx, c.svc.Tenant))
	for i, ref := range refs {
		unresolved := func(err error) error {
			return &ConfigUnresolvedError{Tenant: c.svc.Tenant, Service: c.svc.Name, Source: ref.Source, Path: ref.Path, Err: err}
		}
		if ref.Source != orchestration.ConfigSourceParameter {
			return nil, unresolved(fmt.Errorf("%w: %s references are not delivered on this node", errServiceUnenforceable, ref.Source))
		}
		if subjectErr != nil {
			return nil, unresolved(subjectErr)
		}
		if err := c.authorizeRead(tenantCtx, subject, ref.Path); err != nil {
			return nil, unresolved(err)
		}
		resp, err := reader.GetParameter(tenantCtx, &interfaces.GetParameterRequest{Path: ref.Path, WithDecryption: true})
		if err != nil {
			return nil, unresolved(err)
		}
		if resp == nil || resp.Parameter == nil {
			return nil, unresolved(errors.New("the parameter store answered no parameter"))
		}
		value := resp.Parameter.Value
		if ref.Env != "" {
			out.Env[ref.Env] = string(value)
		} else {
			mount, err := c.writeFile(i, ref, value)
			if err != nil {
				return nil, unresolved(err)
			}
			out.Mounts = append(out.Mounts, mount)
		}
		c.resolved = append(c.resolved, serviceplane.ConfigResolution{
			Kind:    ref.Source,
			Path:    ref.Path,
			Version: parameterVersion(resp.Parameter),
		})
	}
	return out, nil
}

// authorizeRead decides whether subject, the principal the service's role
// is bound to, may read the parameter at path: the path must be in the
// store's canonical form, the role must hold the parameters read
// permission, and no rule may deny it on the path (see
// serviceConfigPathResource).
func (c *serviceConfig) authorizeRead(ctx context.Context, subject *iam.Subject, path string) error {
	if err := checkParameterPath(path); err != nil {
		return err
	}
	role := c.svc.Manifest.Role
	if err := c.launcher.authorizer.Authorize(ctx, subject, serviceConfigResource, serviceConfigAction); err != nil {
		return fmt.Errorf("role %q may not read parameters: %w", role, err)
	}
	for _, action := range []string{serviceConfigAction, serviceConfigPathAction} {
		err := c.launcher.authorizer.Authorize(ctx, subject, serviceConfigPathResource+path, action)
		if err == nil || noRuleNamesPath(err) {
			continue
		}
		return fmt.Errorf("role %q may not read parameter %q (%s): %w", role, path, action, err)
	}
	return nil
}

// noRuleNamesPath reports whether err is RBAC's answer that no permission
// names a path resource, and no ABAC deny.
func noRuleNamesPath(err error) bool {
	var rbacDenied *qrdbsdk.PermissionDeniedError
	var abacDenied *qrdbsdk.ABACPolicyDeniedError
	return errors.As(err, &rbacDenied) && !errors.As(err, &abacDenied)
}

// checkParameterPath refuses a path that is not in the parameter store's
// canonical form: it starts with "/", does not end with "/", and holds no
// empty, "." or ".." segment. Another spelling of a path could otherwise
// pass a rule written on that path. The path is never rewritten.
func checkParameterPath(p string) error {
	if !strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") {
		return fmt.Errorf("parameter path %q is not in the store's form: it must start with \"/\" and not end with \"/\"", p)
	}
	for _, seg := range strings.Split(p[1:], "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("parameter path %q is not in the store's form: it holds an empty, \".\" or \"..\" segment", p)
		}
	}
	return nil
}

// reader answers the parameter store, refusing when none is attached.
func (c *serviceConfig) reader() (serviceParameterReader, error) {
	var reader serviceParameterReader
	if c.launcher.parameters != nil {
		reader = c.launcher.parameters()
	}
	if reader == nil || reflect.ValueOf(reader).IsNil() {
		return nil, fmt.Errorf("%w: no parameter store", errServiceUnenforceable)
	}
	return reader, nil
}

// subject answers the principal the rbac grant bound the service's role
// to, refusing a service whose role is not bound, or bound to another role
// than its manifest names, and a launcher with no authorizer.
func (c *serviceConfig) subject() (*iam.Subject, error) {
	if c.launcher.authorizer == nil || reflect.ValueOf(c.launcher.authorizer).IsNil() {
		return nil, fmt.Errorf("%w: no authorizer for the service's role", errServiceUnenforceable)
	}
	if c.svc.Tenant == "" {
		return nil, fmt.Errorf("%w: the service has no tenant", errServiceUnenforceable)
	}
	role, principal, ok := strings.Cut(c.svc.Grants[serviceplane.GrantRBAC], "@")
	if !ok || role == "" || principal == "" || role != c.svc.Manifest.Role {
		return nil, fmt.Errorf("%w: the service's role %q is not bound to its identity", errServiceUnenforceable, c.svc.Manifest.Role)
	}
	return &iam.Subject{ID: principal, TenantID: c.svc.Tenant, Roles: []string{role}}, nil
}

// writeFile writes one parameter file into the reference's own private
// subdirectory and answers its read-only mount.
func (c *serviceConfig) writeFile(i int, ref orchestration.ContainerConfigRef, value []byte) (orchestration.ContainerMount, error) {
	name := path.Base(path.Clean("/" + ref.Path))
	if name == "/" || name == "." || name == ".." {
		return orchestration.ContainerMount{}, fmt.Errorf("parameter path %q names no file", ref.Path)
	}
	dir := filepath.Join(c.dir, strconv.Itoa(i))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return orchestration.ContainerMount{}, err
	}
	if err := os.WriteFile(filepath.Join(dir, name), value, 0o400); err != nil {
		return orchestration.ContainerMount{}, err
	}
	return orchestration.ContainerMount{
		Source:   dir,
		Target:   ref.MountPath,
		ReadOnly: true,
		Type:     orchestration.MountTypeBind,
	}, nil
}

// cleanup removes the instance's parameter files.
func (c *serviceConfig) cleanup() error {
	if c == nil || c.dir == "" {
		return nil
	}
	return os.RemoveAll(c.dir)
}

// resolutions answers what the launch resolved: kind, path and version.
func (c *serviceConfig) resolutions() []serviceplane.ConfigResolution {
	if c == nil || len(c.resolved) == 0 {
		return nil
	}
	return append([]serviceplane.ConfigResolution(nil), c.resolved...)
}

// parameterVersion answers the version a parameter was read at: the time
// it was last modified, the parameter store keeping no version number.
func parameterVersion(p *interfaces.ParameterValue) string {
	at := p.UpdatedAt
	if at.IsZero() {
		at = p.CreatedAt
	}
	if at.IsZero() {
		return ""
	}
	return at.UTC().Format(time.RFC3339Nano)
}
