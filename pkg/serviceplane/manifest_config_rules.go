package serviceplane

import (
	"path"
	"strings"
)

// The rules in this file refuse, before a service is stored or granted
// anything, the configuration entries that every launch refuses. Each one
// repeats a launch check, which stays in place: the manifest is only the
// first to ask. An entry is refused, never rewritten.

// validateEnvEntry refuses a variable the container runtime's env file
// cannot carry, as validateEnvEntry of pkg/orchestration does at the launch:
// a name that starts with '#' or holds a space or an ASCII control
// character, and a literal value with a line break or a NUL byte. The reason
// never holds the value, which may be sensitive.
func validateEnvEntry(field string, e *EnvVar) error {
	if strings.HasPrefix(e.Name, "#") {
		return &ConfigRefError{Field: field + ".name", Reason: "starts with '#'"}
	}
	for i := 0; i < len(e.Name); i++ {
		if e.Name[i] <= ' ' || e.Name[i] == 0x7f {
			return &ConfigRefError{Field: field + ".name", Reason: "contains a space or a control character"}
		}
	}
	if e.Value != nil && strings.ContainsAny(*e.Value, "\n\r\x00") {
		return &ConfigRefError{Field: field + ".value", Reason: "contains a line break or a NUL byte"}
	}
	return nil
}

// validateParameterPath refuses a path that is not in the parameter store's
// canonical form, as checkParameterPath of pkg/server does at the launch: it
// starts with "/", does not end with "/", and holds no empty, "." or ".."
// segment.
func validateParameterPath(field, p string) error {
	if !strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") {
		return &ConfigRefError{Field: field, Reason: `must start with "/" and not end with "/"`}
	}
	for _, seg := range strings.Split(p[1:], "/") {
		if seg == "" || seg == "." || seg == ".." {
			return &ConfigRefError{Field: field, Reason: `holds an empty, "." or ".." segment`}
		}
	}
	return nil
}

// validateParametersMountPath refuses the mount path of a parameters volume
// that validateConfigMountPath of pkg/orchestration refuses at the launch: a
// path that is not clean or is "/", one a mount option cannot carry, and one
// already in mounted. It adds an accepted path to mounted.
func validateParametersMountPath(field, p string, mounted map[string]bool) error {
	switch {
	case p == "/" || path.Clean(p) != p:
		return &ConfigRefError{Field: field, Reason: `must be a clean path other than "/"`}
	case strings.ContainsAny(p, ",\"\r\n"):
		return &ConfigRefError{Field: field, Reason: "contains a comma, a double quote or a line break"}
	case mounted[p]:
		return &ConfigRefError{Field: field, Reason: "is the mount path of another parameters volume"}
	}
	mounted[p] = true
	return nil
}
