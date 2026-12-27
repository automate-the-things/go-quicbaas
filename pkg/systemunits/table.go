// Copyright (c) 2026 Jeremy Hahn
// Copyright (c) 2026 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

// Package systemunits is the one list of go-quicbaas's first-party units
// (SPEC row system-units): every service outside the core, each a unit of
// the system tenant with its own plugin manifest, identity and role. The
// daemon, the node package and the tests read the list from Table; the
// all-in-one, split and units modes start the same list.
//
// The list is the system manifest, manifests/system.yaml, embedded at build.
// Each entry names a directory holding the unit's plugin manifest
// (plugin.yaml, docs/plugin-manifest/engineering.md §3) and the unit
// template it names (unit.json, a pkg/serviceplane Manifest less its tenant
// and containers, which Table and Unit.Manifest set).
package systemunits

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
	"golang.org/x/mod/semver"
	"gopkg.in/yaml.v3"

	"github.com/jeremyhahn/go-quicbaas/pkg/pluginns"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
)

const (
	// SystemManifestAPIVersion is the one schema version of the system
	// manifest.
	SystemManifestAPIVersion = "systemunits.quicbaas.automatethethings.com/v1"
	// PluginManifestAPIVersion is the plugin manifest schema version the
	// table's plugin manifests carry (docs/plugin-manifest/engineering.md §3).
	PluginManifestAPIVersion = "plugin.automatethethings.com/v1"

	systemManifestFile = "system.yaml"
	pluginManifestFile = "plugin.yaml"
	unitTemplateFile   = "unit.json"

	// pluginIDPrefix is the project label of a plugin of ours
	// (docs/plugin-manifest/engineering.md §4).
	pluginIDPrefix = "quicbaas."
	// namespacePrefix is the reserved descriptor namespace of a unit of
	// the system tenant.
	namespacePrefix = "sys-"
	// rolePrefix begins the role of a plugin: ext.<id>.
	rolePrefix = "ext."
)

//go:embed manifests
var manifests embed.FS

var (
	dnsLabel      = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	permission    = regexp.MustCompile(`^[a-z][a-z0-9_]*(:[a-z][a-z0-9_]*)+$`)
	contractRange = regexp.MustCompile(`^(>=|<=|>|<|=)?\d+(\.\d+){1,2}( (>=|<=|>|<|=)?\d+(\.\d+){1,2})*$`)
)

// Unit is one first-party service outside the core, run as a unit of the
// system tenant.
type Unit struct {
	// Name is the service's name, a DNS label.
	Name string
	// Namespace is the unit's reserved descriptor namespace, sys-<name>.
	Namespace string
	// PluginID is the unit's plugin id, quicbaas.<name>.
	PluginID string
	// Role is the stored role of the system tenant the unit runs under,
	// ext.<plugin id>. It holds exactly the permissions of the plugin
	// manifest's permissions.calls: the unit's grant.
	Role string
	// Plugin is the unit's plugin manifest.
	Plugin PluginManifest
	// template is the unit's descriptor less its containers.
	template serviceplane.Manifest
}

// PluginManifest is the part of a plugin manifest
// (docs/plugin-manifest/engineering.md §3) a first-party unit carries. It is
// decoded closed: a field it does not name is refused.
type PluginManifest struct {
	APIVersion  string            `yaml:"apiVersion"`
	ID          string            `yaml:"id"`
	Version     string            `yaml:"version"`
	Contract    string            `yaml:"contract"`
	Runs        []string          `yaml:"runs"`
	Permissions PluginPermissions `yaml:"permissions"`
	Scope       string            `yaml:"scope"`
	Tenancy     string            `yaml:"tenancy"`
	Isolation   string            `yaml:"isolation"`
	Units       []string          `yaml:"units"`
}

// PluginPermissions is a plugin manifest's permissions: Calls are the host
// API permissions the plugin requests, its grant. A first-party unit serves
// the platform's existing verbs and defines none of its own.
type PluginPermissions struct {
	Calls []string `yaml:"calls"`
}

// systemManifest is the system manifest: the units, in start order.
type systemManifest struct {
	APIVersion string   `yaml:"apiVersion"`
	Units      []string `yaml:"units"`
}

// ManifestError reports a system manifest, plugin manifest or unit template
// the table refuses, naming the file and the field.
type ManifestError struct {
	File   string
	Field  string
	Reason string
}

func (e *ManifestError) Error() string {
	return fmt.Sprintf("system units: %s: %s %s", e.File, e.Field, e.Reason)
}

// RoleDriftError reports a unit's role stored in the system tenant with
// permissions other than its grant. StoreRoles never widens or narrows a
// stored role silently.
type RoleDriftError struct {
	Role   string
	Stored []string
	Want   []string
}

func (e *RoleDriftError) Error() string {
	return fmt.Sprintf("system units: role %q is stored with permissions %v, want %v", e.Role, e.Stored, e.Want)
}

// Table answers the first-party units in the system manifest's order. Each
// call decodes the embedded manifests afresh, so a caller may change what
// it is given.
func Table() ([]Unit, error) {
	sub, err := fs.Sub(manifests, "manifests")
	if err != nil {
		return nil, fmt.Errorf("system units: open the embedded manifests: %w", err)
	}
	return load(sub)
}

// Permissions answers the unit's grant: the permissions its role holds.
func (u Unit) Permissions() []string {
	return slices.Clone(u.Plugin.Permissions.Calls)
}

// Manifest answers the unit's service-plane manifest in the system tenant,
// running img as its one main container, named for the unit: the release
// pins the image every unit runs. The manifest is validated as Sign and
// deploy validate it.
func (u Unit) Manifest(img serviceplane.Image) (*serviceplane.Manifest, error) {
	// A copy through the template's own encoding: the caller may change
	// what it is given without reaching the table.
	data, err := json.Marshal(u.template)
	if err != nil {
		return nil, fmt.Errorf("system units: unit %s: encode its template: %w", u.Name, err)
	}
	var m serviceplane.Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("system units: unit %s: copy its template: %w", u.Name, err)
	}
	m.Tenant = qrdbsdk.SystemTenantID
	// A unit is one main container, named for the unit, running the
	// release's image.
	m.Containers = []serviceplane.Container{{Name: u.Name, Role: serviceplane.RoleMain, Image: img}}
	if err := m.Validate(); err != nil {
		return nil, fmt.Errorf("system units: unit %s: %w", u.Name, err)
	}
	return &m, nil
}

// StoreRoles stores each unit's role in the system tenant through roles,
// holding exactly the unit's grant. A role already stored with that grant is
// left as it is; one stored with any other permissions is refused with a
// RoleDriftError and left unchanged.
func StoreRoles(ctx context.Context, roles qrdbtransport.RoleClient, units []Unit) error {
	if roles == nil {
		return errors.New("system units: store roles: no role client")
	}
	for _, u := range units {
		want := sortedPermissions(u.Permissions())
		if u.Role == "" || len(want) == 0 {
			return fmt.Errorf("system units: store roles: unit %q has no role or no grant", u.Name)
		}
		stored, err := roles.GetRoleByName(ctx, &qrdbtransport.GetRoleByNameRequest{
			TenantID: qrdbsdk.SystemTenantID,
			Name:     u.Role,
		})
		var notFound *qrdbsdk.RoleNotFoundError
		switch {
		case errors.As(err, &notFound):
			if _, err := roles.CreateRole(ctx, &qrdbtransport.CreateRoleRequest{
				Name:        u.Role,
				TenantID:    qrdbsdk.SystemTenantID,
				Permissions: want,
			}); err != nil {
				return fmt.Errorf("system units: create role %q of unit %s: %w", u.Role, u.Name, err)
			}
		case err != nil:
			return fmt.Errorf("system units: read role %q of unit %s: %w", u.Role, u.Name, err)
		case stored == nil:
			return fmt.Errorf("system units: read role %q of unit %s: no role and no error", u.Role, u.Name)
		default:
			got := sortedPermissions(stored.Permissions)
			if !slices.Equal(got, want) {
				return &RoleDriftError{Role: u.Role, Stored: got, Want: want}
			}
		}
	}
	return nil
}

func sortedPermissions(p []string) []string {
	out := slices.Clone(p)
	slices.Sort(out)
	return slices.Compact(out)
}

// load decodes and checks the system manifest and every unit it names in
// fsys. Any refusal refuses the whole table.
func load(fsys fs.FS) ([]Unit, error) {
	var sm systemManifest
	if err := decodeYAML(fsys, systemManifestFile, &sm); err != nil {
		return nil, err
	}
	if sm.APIVersion != SystemManifestAPIVersion {
		return nil, &ManifestError{File: systemManifestFile, Field: "apiVersion", Reason: fmt.Sprintf("is %q, want %q", sm.APIVersion, SystemManifestAPIVersion)}
	}
	if len(sm.Units) == 0 {
		return nil, &ManifestError{File: systemManifestFile, Field: "units", Reason: "is empty"}
	}
	units := make([]Unit, 0, len(sm.Units))
	seen := make(map[string]struct{}, len(sm.Units))
	for _, name := range sm.Units {
		if !dnsLabel.MatchString(name) {
			return nil, &ManifestError{File: systemManifestFile, Field: "units", Reason: fmt.Sprintf("entry %q is not a DNS label", name)}
		}
		if _, dup := seen[name]; dup {
			return nil, &ManifestError{File: systemManifestFile, Field: "units", Reason: fmt.Sprintf("names %q twice", name)}
		}
		seen[name] = struct{}{}
		u, err := loadUnit(fsys, name)
		if err != nil {
			return nil, err
		}
		units = append(units, u)
	}
	return units, nil
}

func loadUnit(fsys fs.FS, name string) (Unit, error) {
	file := path.Join(name, pluginManifestFile)
	var pm PluginManifest
	if err := decodeYAML(fsys, file, &pm); err != nil {
		return Unit{}, err
	}
	if err := checkPlugin(file, name, &pm); err != nil {
		return Unit{}, err
	}
	u := Unit{
		Name:      name,
		Namespace: namespacePrefix + name,
		PluginID:  pm.ID,
		Role:      rolePrefix + pm.ID,
		Plugin:    pm,
	}
	tfile := path.Join(name, pm.Units[0])
	if err := decodeJSON(fsys, tfile, &u.template); err != nil {
		return Unit{}, err
	}
	if err := checkTemplate(tfile, u); err != nil {
		return Unit{}, err
	}
	return u, nil
}

// isSemver reports whether v is a full semantic version MAJOR.MINOR.PATCH
// with a leading v.
func isSemver(v string) bool {
	return semver.IsValid(v) && semver.Canonical(v)+semver.Build(v) == v
}

// contractSatisfiable reports whether some version MAJOR.MINOR.PATCH
// satisfies every bound of r, which matches contractRange. A bound without
// an operator means =, and one without a patch means patch 0. A version part
// past 32 bits is refused.
//
// The lowest version that satisfies a range is 0.0.0, the version of a
// bound, or the version of a bound with its patch plus 1 (the first above a
// > bound). So the range is satisfiable exactly when one of these satisfies
// every bound.
func contractSatisfiable(r string) bool {
	type bound struct {
		op      string
		version [3]uint64
	}
	var bounds []bound
	candidates := [][3]uint64{{}}
	for _, f := range strings.Split(r, " ") {
		number := strings.TrimLeft(f, "<>=")
		b := bound{op: strings.TrimSuffix(f, number)}
		for i, part := range strings.Split(number, ".") {
			n, err := strconv.ParseUint(part, 10, 32)
			if err != nil {
				return false
			}
			b.version[i] = n
		}
		bounds = append(bounds, b)
		next := b.version
		next[2]++
		candidates = append(candidates, b.version, next)
	}
	return slices.ContainsFunc(candidates, func(v [3]uint64) bool {
		return !slices.ContainsFunc(bounds, func(b bound) bool {
			c := slices.Compare(v[:], b.version[:])
			switch b.op {
			case ">=":
				return c < 0
			case "<=":
				return c > 0
			case ">":
				return c <= 0
			case "<":
				return c >= 0
			default:
				return c != 0
			}
		})
	})
}

func checkPlugin(file, name string, pm *PluginManifest) error {
	refuse := func(field, reason string) error {
		return &ManifestError{File: file, Field: field, Reason: reason}
	}
	switch {
	case pm.APIVersion != PluginManifestAPIVersion:
		return refuse("apiVersion", fmt.Sprintf("is %q, want %q", pm.APIVersion, PluginManifestAPIVersion))
	case pm.ID != pluginIDPrefix+name:
		return refuse("id", fmt.Sprintf("is %q, want %q", pm.ID, pluginIDPrefix+name))
	case strings.TrimSpace(pm.Version) == "":
		return refuse("version", "is empty")
	case !isSemver("v" + pm.Version):
		return refuse("version", fmt.Sprintf("is %q, want a semantic version MAJOR.MINOR.PATCH", pm.Version))
	case strings.TrimSpace(pm.Contract) == "":
		return refuse("contract", "is empty")
	case !contractRange.MatchString(pm.Contract):
		return refuse("contract", fmt.Sprintf("is %q, want a version range such as \">=1.0 <2.0\"", pm.Contract))
	case !contractSatisfiable(pm.Contract):
		return refuse("contract", fmt.Sprintf("is %q, a range no version satisfies", pm.Contract))
	case len(pm.Runs) == 0:
		return refuse("runs", "is empty")
	case pm.Scope != "system":
		return refuse("scope", fmt.Sprintf("is %q, want system: a unit of the system tenant is granted by the operator", pm.Scope))
	case pm.Tenancy != "tenant" && pm.Tenancy != "shared":
		return refuse("tenancy", fmt.Sprintf("is %q, want tenant or shared", pm.Tenancy))
	case strings.TrimSpace(pm.Isolation) == "":
		return refuse("isolation", "is empty")
	case pm.Isolation != "container" && pm.Isolation != "vm" && pm.Isolation != "confidential-vm":
		return refuse("isolation", fmt.Sprintf("is %q, want container, vm or confidential-vm", pm.Isolation))
	case len(pm.Units) != 1 || pm.Units[0] != unitTemplateFile:
		return refuse("units", fmt.Sprintf("is %v, want [%s]: one unit per service", pm.Units, unitTemplateFile))
	case len(pm.Permissions.Calls) == 0:
		return refuse("permissions.calls", "is empty: a unit's role holds exactly its grant")
	}
	for _, r := range pm.Runs {
		if r != "in-process" && r != "sandboxed" {
			return refuse("runs", fmt.Sprintf("names %q, want in-process or sandboxed", r))
		}
	}
	seen := make(map[string]struct{}, len(pm.Permissions.Calls))
	for _, p := range pm.Permissions.Calls {
		if !permission.MatchString(p) {
			return refuse("permissions.calls", fmt.Sprintf("names %q, which is not one resource:action permission (no wildcard)", p))
		}
		if _, dup := seen[p]; dup {
			return refuse("permissions.calls", fmt.Sprintf("names %q twice", p))
		}
		seen[p] = struct{}{}
	}
	return nil
}

func checkTemplate(file string, u Unit) error {
	t := u.template
	refuse := func(field, reason string) error {
		return &ManifestError{File: file, Field: field, Reason: reason}
	}
	switch {
	case t.Tenant != "":
		return refuse("tenant", "is set: every unit is the system tenant's, which the table sets")
	case len(t.Containers) != 0:
		return refuse("containers", "is set: the release pins the image every unit runs")
	case t.Name != u.Name:
		return refuse("name", fmt.Sprintf("is %q, want %q", t.Name, u.Name))
	case t.Namespace != u.Namespace:
		return refuse("namespace", fmt.Sprintf("is %q, want %q", t.Namespace, u.Namespace))
	case !pluginns.IsReserved(pluginns.SurfaceDescriptor, t.Namespace):
		return refuse("namespace", fmt.Sprintf("%q is not a reserved descriptor namespace", t.Namespace))
	case t.Role != u.Role:
		return refuse("role", fmt.Sprintf("is %q, want %q: a unit runs under its own role", t.Role, u.Role))
	case t.Class != "" && t.Class != serviceplane.ClassStandard:
		return refuse("class", "is not standard: no unit holds a privileged class")
	}
	// The rest of the template is checked as deploy checks it, for a
	// stand-in image: the containers are the one field the release sets.
	if _, err := u.Manifest(standInImage); err != nil {
		return refuse("manifest", err.Error())
	}
	return nil
}

// standInImage completes a template for its check at load.
var standInImage = serviceplane.Image{
	Reference:  "quicbaasd",
	Digest:     "sha256:" + strings.Repeat("0", 64),
	Provenance: "stand-in",
}

func decodeYAML(fsys fs.FS, file string, v any) error {
	data, err := fs.ReadFile(fsys, file)
	if err != nil {
		return &ManifestError{File: file, Field: "file", Reason: "cannot be read: " + err.Error()}
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(v); err != nil {
		return &ManifestError{File: file, Field: "manifest", Reason: "does not decode: " + err.Error()}
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return &ManifestError{File: file, Field: "manifest", Reason: "holds more than one document"}
	}
	return nil
}

func decodeJSON(fsys fs.FS, file string, v any) error {
	data, err := fs.ReadFile(fsys, file)
	if err != nil {
		return &ManifestError{File: file, Field: "file", Reason: "cannot be read: " + err.Error()}
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return &ManifestError{File: file, Field: "manifest", Reason: "does not decode: " + err.Error()}
	}
	if !errors.Is(dec.Decode(&struct{}{}), io.EOF) {
		return &ManifestError{File: file, Field: "manifest", Reason: "trailing data after the template"}
	}
	return nil
}
