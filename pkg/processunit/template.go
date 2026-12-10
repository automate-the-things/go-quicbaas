package processunit

import (
	"fmt"
	"path"
	"strings"
)

// Class is the unit class of a template's container entry.
type Class string

const (
	// ClassContainer runs an OCI image in a sandbox; it is the default.
	ClassContainer Class = "container"
	// ClassProcess runs a signed host binary under the node agent.
	ClassProcess Class = "process"
)

// IsolationNode is the only isolation class a process unit may have.
const IsolationNode = "node"

// ParseClass parses a unit class; the empty string is ClassContainer.
func ParseClass(s string) (Class, error) {
	switch Class(s) {
	case "", ClassContainer:
		return ClassContainer, nil
	case ClassProcess:
		return ClassProcess, nil
	default:
		return "", fieldErr("class", "unknown unit class %q", s)
	}
}

// Binary names the host binary a process unit runs.
type Binary struct {
	// Path is the absolute path of the binary on the node.
	Path string
	// Digest is the binary's digest with its algorithm identifier.
	Digest string
}

// Resources are resource quantities; zero means not set.
type Resources struct {
	CPUMillis   int64
	MemoryBytes int64
	Pids        int64
}

// SecurityRequest is what a template asks for; the policy decides.
type SecurityRequest struct {
	Capabilities         []string
	SeccompProfileDigest string
	RunAsUser            *int64
	RunAsGroup           *int64
}

// Template is the container entry of a unit of class process.
type Template struct {
	Class          Class
	IsolationClass string
	Image          string
	Binary         Binary
	Command        []string
	Args           []string
	Env            map[string]string
	WorkingDir     string
	Requests       Resources
	Limits         Resources
	Security       SecurityRequest
	VolumeMounts   []string
	HasProbes      bool
}

// Validate enforces every rule of the process class that needs no policy.
func (t *Template) Validate() error {
	if t == nil {
		return fieldErr("template", "is nil")
	}
	if t.Class != ClassProcess {
		return fieldErr("class", "must be %q, got %q", ClassProcess, t.Class)
	}
	if t.IsolationClass != "" && t.IsolationClass != IsolationNode {
		return fieldErr("isolationClass", "must be %q for a process unit, got %q", IsolationNode, t.IsolationClass)
	}
	if t.Image != "" {
		return fieldErr("image", "must not be set for a process unit")
	}
	if err := validateAbsPath("binary.path", t.Binary.Path, true); err != nil {
		return err
	}
	if err := ValidateDigest(t.Binary.Digest); err != nil {
		return fieldErr("binary.digest", "%v", err)
	}
	if len(t.VolumeMounts) > 0 {
		return fieldErr("volumeMounts", "must not be set for a process unit")
	}
	if t.HasProbes {
		return fieldErr("probes", "must not be set for a process unit; readiness uses the notify socket")
	}
	if t.WorkingDir != "" {
		if err := validateAbsPath("workingDir", t.WorkingDir, false); err != nil {
			return err
		}
	}
	for name := range t.Env {
		if name == "" {
			return fieldErr("env", "variable name must not be empty")
		}
		if strings.ContainsAny(name, "=\x00") {
			return fieldErr("env", "malformed variable name %q", name)
		}
	}
	if err := validateResources("requests", t.Requests); err != nil {
		return err
	}
	if err := validateResources("limits", t.Limits); err != nil {
		return err
	}
	if err := limitsNotBelowRequests(t.Requests, t.Limits); err != nil {
		return err
	}
	for _, c := range t.Security.Capabilities {
		if _, err := normalizeCapability(c); err != nil {
			return fieldErr("securityContext.capabilities", "%v", err)
		}
	}
	if d := t.Security.SeccompProfileDigest; d != "" {
		if err := ValidateDigest(d); err != nil {
			return fieldErr("securityContext.seccompProfileDigest", "%v", err)
		}
	}
	if u := t.Security.RunAsUser; u != nil && *u < 0 {
		return fieldErr("securityContext.runAsUser", "must not be negative")
	}
	if g := t.Security.RunAsGroup; g != nil && *g < 0 {
		return fieldErr("securityContext.runAsGroup", "must not be negative")
	}
	return nil
}

func validateAbsPath(field, p string, required bool) error {
	if p == "" {
		if required {
			return fieldErr(field, "is required")
		}
		return nil
	}
	if strings.ContainsRune(p, 0) {
		return fieldErr(field, "must not contain NUL")
	}
	if !path.IsAbs(p) {
		return fieldErr(field, "must be absolute, got %q", p)
	}
	if path.Clean(p) != p {
		return fieldErr(field, "must be clean, got %q", p)
	}
	return nil
}

func validateResources(field string, r Resources) error {
	if r.CPUMillis < 0 {
		return fieldErr(field+".cpu", "must not be negative")
	}
	if r.MemoryBytes < 0 {
		return fieldErr(field+".memory", "must not be negative")
	}
	if r.Pids < 0 {
		return fieldErr(field+".pids", "must not be negative")
	}
	return nil
}

func limitsNotBelowRequests(req, lim Resources) error {
	check := func(name string, r, l int64) error {
		if l > 0 && r > l {
			return fieldErr("limits."+name, "limit %d is below request %d", l, r)
		}
		return nil
	}
	if err := check("cpu", req.CPUMillis, lim.CPUMillis); err != nil {
		return err
	}
	if err := check("memory", req.MemoryBytes, lim.MemoryBytes); err != nil {
		return err
	}
	return check("pids", req.Pids, lim.Pids)
}

var digestHexLen = map[string]int{"sha256": 64, "sha384": 96, "sha512": 128}

// ValidateDigest accepts only a lowercase sha256, sha384 or sha512 digest
// of the form "<alg>:<hex>".
func ValidateDigest(d string) error {
	alg, hexPart, ok := strings.Cut(d, ":")
	if !ok {
		return fmt.Errorf("digest %q has no algorithm identifier", d)
	}
	want, known := digestHexLen[alg]
	if !known {
		return fmt.Errorf("digest algorithm %q is not sha256, sha384 or sha512", alg)
	}
	if len(hexPart) != want {
		return fmt.Errorf("%s digest must have %d hex characters, got %d", alg, want, len(hexPart))
	}
	for _, r := range hexPart {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return fmt.Errorf("digest %q is not lowercase hex", d)
		}
	}
	return nil
}

// normalizeCapability upper-cases a capability name and strips the CAP_
// prefix; ALL and malformed names are refused.
func normalizeCapability(raw string) (string, error) {
	name := strings.ToUpper(strings.TrimSpace(raw))
	name = strings.TrimPrefix(name, "CAP_")
	if name == "" {
		return "", fmt.Errorf("capability name cannot be empty")
	}
	if name == "ALL" {
		return "", fmt.Errorf("capability ALL cannot be granted")
	}
	for _, r := range name {
		if (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' {
			return "", fmt.Errorf("malformed capability name %q", raw)
		}
	}
	return name, nil
}
