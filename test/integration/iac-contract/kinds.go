//go:build integration

// Package iaccontract checks SPEC row iac-contract (#3524): every kind an
// infrastructure-as-code provider manages reads back exactly what was
// written. Each kind is one entry of Kinds; the tests in this package drive
// every entry the same way, so a new kind needs a table entry and no new
// test code.
package iaccontract

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/test/integration/cli"
)

// Field is one field of a kind's SDK create request.
type Field struct {
	// Name is the field of the create request (and of the update request,
	// where it has one of the same name).
	Name string
	// Read is the dotted Go path of the field in the read type; "" means
	// Name. NotStored marks a write-only field the read never carries.
	Read string
	// Value is written on create. Name and Tenant stand for the run's
	// unique name and tenant.
	Value any
	// Want is the value the read must return after create; nil means Value.
	Want any
	// Update is written by the update; nil means the field is not updated,
	// which only a ReplaceOnly or skipped field may be. On a ReplaceOnly
	// field it is the value an update must be refused for. Renamed stands
	// for the run's unique name with a suffix.
	Update any
	// UpdateWant is the value the read must return after update; nil means
	// Update.
	UpdateWant any
	// Refuse lists values every transport refuses on create with a typed
	// error, because the server cannot store them. A field with Refuse and
	// no Value is never stored, so the read never carries it.
	Refuse []any
	// Skip, when set, is why the table does not write this field: it needs
	// a referent (a fleet node, an agent, a KMS key, a secret) the table
	// does not create. The field is still declared, so its read path is
	// accounted for.
	Skip string
}

// NotStored is the Read path of a write-only field.
const NotStored = "-"

type placeholder string

// Name, Tenant and Renamed are placeholders a Field's values may hold.
const (
	Name    placeholder = "<name>"
	Tenant  placeholder = "<tenant>"
	Renamed placeholder = "<renamed>"
)

// CLIOps builds the CLI arguments of a kind's verbs. The runner adds the
// transport and credential flags.
type CLIOps struct {
	// Create returns the arguments that create req (a pointer to the
	// kind's create request). It may write files under t.TempDir().
	Create func(t *testing.T, tenant string, req any) []string
	// Update returns the arguments that change the stored object with ID
	// id to req: the create request holding every field's update value.
	Update    func(t *testing.T, tenant, id string, req any) []string
	Get       func(tenant, id string) []string
	GetByName func(tenant, name string) []string
	Delete    func(tenant, id string) []string
	// Skip lists transports the kind's CLI verbs do not run on, with
	// SkipReason saying why.
	Skip       []cli.Transport
	SkipReason string
	// SystemAdminWrites marks a kind whose writes run as the system admin,
	// so the transports that refuse a system admin acting for another tenant
	// must refuse them.
	SystemAdminWrites bool
	// ExistingName names an object every tenant has from the start. Where
	// the create is refused, the tenant admin looks it up by that name, so
	// GetByName runs on those transports too. A kind may leave it empty
	// only when a new tenant holds no such object: a new tenant has no
	// policy of its own, so the policy kind leaves it empty.
	ExistingName string
	// ExistingNameRefused lists the transports that must refuse that lookup
	// to the tenant admin as FORBIDDEN. On every other transport it must
	// return the object.
	ExistingNameRefused []cli.Transport
}

// SDKOps calls a kind's verbs through sdk/go. Requests and results are
// pointers to the kind's request and read types.
type SDKOps struct {
	Create    func(ctx context.Context, c quicbaas.Client, tenant string, req any) (any, error)
	Get       func(ctx context.Context, c quicbaas.Client, tenant, id string) (any, error)
	GetByName func(ctx context.Context, c quicbaas.Client, tenant, name string) (any, error)
	// Update applies req, a pointer to the kind's update request; the op
	// sets the request's own addressing fields from tenant and id.
	Update func(ctx context.Context, c quicbaas.Client, tenant, id string, req any) (any, error)
	Delete func(ctx context.Context, c quicbaas.Client, tenant, id string) error
	// RefusedField returns the field err refuses as one the server cannot
	// store, lower-case as the error names it, or "" when err is not that
	// refusal. A kind with a Refuse value must set it.
	RefusedField func(err error) string
}

// Kind is one entry of the iac-contract table.
type Kind struct {
	Name string
	// Request, UpdateRequest and Read are the SDK create request, update
	// request and read types (not pointers).
	Request, UpdateRequest, Read reflect.Type
	// Noun is the CLI noun of the kind.
	Noun   string
	Fields []Field
	// Scope is the read path of the tenant the calls name.
	Scope string
	// IDPath is the read path of the key get, update and delete take.
	IDPath string
	// ReadOnly lists read paths no request sets (a path covers everything
	// beneath it).
	ReadOnly []string
	// ReplaceOnly lists create fields an update cannot change. If the
	// update request has a field of that name, the update that sets it
	// must be refused.
	ReplaceOnly []string
	// UpdateOnly lists update-request fields with no create twin, with why
	// the table does not drive them.
	UpdateOnly map[string]string
	// ElementSkip lists fields of the struct elements of a written slice
	// field, by read path (Rules[].Subjects; a path covers everything
	// beneath it), that no element of the field's create or update value
	// sets, with why. Every other element field must be set, non-zero, in
	// at least one element of the field's create or update value.
	ElementSkip map[string]string
	CLI         CLIOps
	SDK         SDKOps
}

// Kinds is the iac-contract table.
var Kinds = []Kind{policyKind, projectKind, roleKind}

// readPath returns f's read path.
func (f Field) readPath() string {
	if f.Read == "" {
		return f.Name
	}
	return f.Read
}

// written reports whether the table writes f on create.
func (f Field) written() bool { return f.Skip == "" && f.Value != nil }

// resolve replaces a placeholder with the run's value.
func resolve(v any, name, tenant string) any {
	switch v {
	case Name:
		return name
	case Tenant:
		return tenant
	case Renamed:
		return name + "-2"
	}
	return v
}

// setField sets dst's field to v, converting v or taking its address when
// the field is a pointer.
func setField(dst reflect.Value, field string, v any) error {
	f := dst.FieldByName(field)
	if !f.IsValid() {
		return fmt.Errorf("%s has no field %s", dst.Type(), field)
	}
	val := reflect.ValueOf(v)
	if f.Kind() == reflect.Pointer && val.Kind() != reflect.Pointer {
		p := reflect.New(f.Type().Elem())
		if !val.Type().ConvertibleTo(p.Elem().Type()) {
			return fmt.Errorf("%s.%s: %T does not convert to %s", dst.Type(), field, v, p.Elem().Type())
		}
		p.Elem().Set(val.Convert(p.Elem().Type()))
		f.Set(p)
		return nil
	}
	if !val.Type().ConvertibleTo(f.Type()) {
		return fmt.Errorf("%s.%s: %T does not convert to %s", dst.Type(), field, v, f.Type())
	}
	f.Set(val.Convert(f.Type()))
	return nil
}

// CreateRequest returns a pointer to k's create request with every written
// field at its create value.
func (k Kind) CreateRequest(name, tenant string) (any, error) {
	req := reflect.New(k.Request)
	for _, f := range k.Fields {
		if !f.written() {
			continue
		}
		if err := setField(req.Elem(), f.Name, resolve(f.Value, name, tenant)); err != nil {
			return nil, err
		}
	}
	return req.Interface(), nil
}

// UpdatedCreateRequest returns the create request a CLI update renders:
// every written field at its update value, or its create value when the
// field is not updated.
func (k Kind) UpdatedCreateRequest(name, tenant string) (any, error) {
	req := reflect.New(k.Request)
	for _, f := range k.Fields {
		if !f.written() {
			continue
		}
		v := f.Value
		if k.updates(f) {
			v = f.Update
		}
		if err := setField(req.Elem(), f.Name, resolve(v, name, tenant)); err != nil {
			return nil, err
		}
	}
	return req.Interface(), nil
}

// UpdateRequestValue returns a pointer to k's update request with every
// updated field at its update value.
func (k Kind) UpdateRequestValue(name, tenant string) (any, error) {
	req := reflect.New(k.UpdateRequest)
	for _, f := range k.Fields {
		if !f.written() || !k.updates(f) {
			continue
		}
		if err := setField(req.Elem(), f.Name, resolve(f.Update, name, tenant)); err != nil {
			return nil, err
		}
	}
	return req.Interface(), nil
}

// updates reports whether the update changes f. A ReplaceOnly field's
// Update value is the one an update must be refused for.
func (k Kind) updates(f Field) bool {
	return f.Update != nil && !contains(k.ReplaceOnly, f.Name)
}

// field returns the table field named name.
func (k Kind) field(name string) Field {
	for _, f := range k.Fields {
		if f.Name == name {
			return f
		}
	}
	return Field{}
}

// FinalName is the name the object has after the update.
func (k Kind) FinalName(name string) string {
	for _, f := range k.Fields {
		if f.Name == "Name" && k.updates(f) && f.Update == Renamed {
			return name + "-2"
		}
	}
	return name
}

// lookup returns the value at a dotted path of v, a struct or a pointer to
// one.
func lookup(v reflect.Value, path string) (reflect.Value, error) {
	for _, part := range strings.Split(path, ".") {
		for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
			if v.IsNil() {
				return reflect.Value{}, fmt.Errorf("nil before %s in %s", part, path)
			}
			v = v.Elem()
		}
		if v.Kind() != reflect.Struct {
			return reflect.Value{}, fmt.Errorf("%s is not a struct at %s", v.Type(), part)
		}
		v = v.FieldByName(part)
		if !v.IsValid() {
			return reflect.Value{}, fmt.Errorf("no field %s in %s", part, path)
		}
	}
	return v, nil
}

// sameValue reports whether got equals want once want is converted to
// got's type. Both are compared in their JSON form, so an absent and an
// empty collection are told apart only as JSON tells them apart.
func sameValue(got reflect.Value, want any) (bool, string, string) {
	w := reflect.ValueOf(want)
	if w.Type().ConvertibleTo(got.Type()) {
		w = w.Convert(got.Type())
	}
	g, _ := json.Marshal(got.Interface())
	e, _ := json.Marshal(w.Interface())
	return string(g) == string(e), string(g), string(e)
}

// CheckRead fails t for every written field of k whose read value in read
// (a pointer to k's read type) is not its expected value. updated selects
// the values after the update.
func (k Kind) CheckRead(t *testing.T, read any, name, tenant string, updated bool) {
	t.Helper()
	rv := reflect.ValueOf(read)
	check := func(path string, want any) {
		got, err := lookup(rv, path)
		if err != nil {
			t.Errorf("%s: read %s: %v", k.Name, path, err)
			return
		}
		if ok, g, e := sameValue(got, want); !ok {
			t.Errorf("%s: %s reads back %s, want %s", k.Name, path, g, e)
		}
	}
	check(k.Scope, tenant)
	for _, f := range k.Fields {
		if !f.written() || f.readPath() == NotStored {
			continue
		}
		want := f.Value
		if f.Want != nil {
			want = f.Want
		}
		if updated && k.updates(f) {
			want = f.Update
			if f.UpdateWant != nil {
				want = f.UpdateWant
			}
		}
		check(f.readPath(), resolve(want, name, tenant))
	}
}

// ID returns the key of the object read describes.
func (k Kind) ID(read any) (string, error) {
	v, err := lookup(reflect.ValueOf(read), k.IDPath)
	if err != nil {
		return "", err
	}
	return v.String(), nil
}

// leaves returns the dotted paths of the fields of t, descending into
// structs declared in root's package, and into the struct elements (or
// pointers to them) of slices and arrays declared there, named with "[]"
// (Rules[].Subjects). It stops at anything else, and at a type already on
// the path, so a recursive type (a condition's sub-conditions) is one leaf.
func leaves(t reflect.Type, root reflect.Type, prefix string) []string {
	return leavesBelow(t, root, prefix, map[reflect.Type]bool{t: true})
}

// leavesBelow is leaves with the struct types on the path so far.
func leavesBelow(t reflect.Type, root reflect.Type, prefix string, onPath map[reflect.Type]bool) []string {
	var out []string
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		path := prefix + f.Name
		ft, sep := f.Type, "."
		if ft.Kind() == reflect.Slice || ft.Kind() == reflect.Array {
			ft, sep = ft.Elem(), "[]."
			if ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
		}
		if ft.Kind() == reflect.Struct && ft.PkgPath() == root.PkgPath() && !onPath[ft] {
			onPath[ft] = true
			out = append(out, leavesBelow(ft, root, path+sep, onPath)...)
			delete(onPath, ft)
			continue
		}
		out = append(out, path)
	}
	return out
}

// covers reports whether a declared path covers leaf: the leaf itself, a
// field beneath it, or the elements of it.
func covers(declared, leaf string) bool {
	return declared == leaf || strings.HasPrefix(leaf, declared+".") || strings.HasPrefix(leaf, declared+"[]")
}

// exercised reports whether path, a read path relative to v ("[]" steps
// into every element), reaches a non-zero value in v.
func exercised(v reflect.Value, path string) bool {
	path = strings.TrimPrefix(path, ".")
	for v.IsValid() && (v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface) {
		if v.IsNil() {
			return false
		}
		v = v.Elem()
	}
	switch {
	case !v.IsValid():
		return false
	case path == "":
		return !v.IsZero()
	case strings.HasPrefix(path, "[]"):
		if v.Kind() != reflect.Slice && v.Kind() != reflect.Array {
			return false
		}
		for i := 0; i < v.Len(); i++ {
			if exercised(v.Index(i), path[len("[]"):]) {
				return true
			}
		}
		return false
	case v.Kind() != reflect.Struct:
		return false
	}
	name, rest := path, ""
	if i := strings.IndexAny(path, ".["); i >= 0 {
		name, rest = path[:i], path[i:]
	}
	return exercised(v.FieldByName(name), rest)
}

// elementGap returns why leaf, a field of the elements of a slice of k's
// read type, is not accounted for, or "" when it is: it is ReadOnly or in
// ElementSkip, the slice's field is skipped or only refused, or the field's
// create or update value sets it in some element.
func (k Kind) elementGap(leaf string) string {
	for _, p := range k.ReadOnly {
		if covers(p, leaf) {
			return ""
		}
	}
	for p, why := range k.ElementSkip {
		if why != "" && covers(p, leaf) {
			return ""
		}
	}
	for _, f := range k.Fields {
		p := f.readPath()
		if p == NotStored || !covers(p, leaf) {
			continue
		}
		if !f.written() && (f.Skip != "" || len(f.Refuse) > 0) {
			return ""
		}
		rest := strings.TrimPrefix(leaf, p)
		if f.written() && (exercised(reflect.ValueOf(f.Value), rest) ||
			(k.updates(f) && exercised(reflect.ValueOf(f.Update), rest))) {
			return ""
		}
		return fmt.Sprintf("%s: element field %s is set by no element of %s and not in ElementSkip", k.Name, leaf, f.Name)
	}
	return fmt.Sprintf("%s: read field %s is neither written by a field nor ReadOnly", k.Name, leaf)
}

// Coverage returns every way k's declarations fall short of its SDK types:
// a create-request field not declared, a read leaf that no field reads and
// that is not ReadOnly, a field of a slice's struct elements that no element
// of the table's values sets and that is not in ElementSkip, an
// update-request field that is neither a field nor UpdateOnly, a field not
// updated that is not ReplaceOnly. Empty means the table accounts for every
// field.
func (k Kind) Coverage() []string {
	var gaps []string
	fields := map[string]Field{}
	var readPaths []string
	for _, f := range k.Fields {
		fields[f.Name] = f
		if p := f.readPath(); p != NotStored {
			readPaths = append(readPaths, p)
		}
	}
	readPaths = append(append(readPaths, k.Scope, k.IDPath), k.ReadOnly...)
	for i := 0; i < k.Request.NumField(); i++ {
		sf := k.Request.Field(i)
		if sf.IsExported() {
			if _, ok := fields[sf.Name]; !ok {
				gaps = append(gaps, fmt.Sprintf("%s: create field %s is not in the table", k.Name, sf.Name))
			}
		}
	}
	for _, f := range k.Fields {
		if _, ok := k.Request.FieldByName(f.Name); !ok {
			gaps = append(gaps, fmt.Sprintf("%s: table field %s is not a create field", k.Name, f.Name))
		}
		if p := f.readPath(); p != NotStored {
			if _, err := lookup(reflect.New(k.Read), p); err != nil {
				gaps = append(gaps, fmt.Sprintf("%s: field %s reads %s: %v", k.Name, f.Name, p, err))
			}
		}
		if f.written() && f.Update == nil && !contains(k.ReplaceOnly, f.Name) {
			gaps = append(gaps, fmt.Sprintf("%s: field %s is neither updated nor ReplaceOnly", k.Name, f.Name))
		}
		if f.written() && k.updates(f) {
			if _, ok := k.UpdateRequest.FieldByName(f.Name); !ok {
				gaps = append(gaps, fmt.Sprintf("%s: field %s has an update value but no update field", k.Name, f.Name))
			}
		}
	}
	readLeaves := leaves(k.Read, k.Read, "")
	for _, leaf := range readLeaves {
		if strings.Contains(leaf, "[]") {
			if gap := k.elementGap(leaf); gap != "" {
				gaps = append(gaps, gap)
			}
			continue
		}
		found := false
		for _, p := range readPaths {
			if covers(p, leaf) {
				found = true
				break
			}
		}
		if !found {
			gaps = append(gaps, fmt.Sprintf("%s: read field %s is neither written by a field nor ReadOnly", k.Name, leaf))
		}
	}
	for i := 0; i < k.UpdateRequest.NumField(); i++ {
		sf := k.UpdateRequest.Field(i)
		if !sf.IsExported() {
			continue
		}
		_, isField := fields[sf.Name]
		_, isUpdateOnly := k.UpdateOnly[sf.Name]
		if !isField && !isUpdateOnly {
			gaps = append(gaps, fmt.Sprintf("%s: update field %s is neither a table field nor UpdateOnly", k.Name, sf.Name))
		}
	}
	skips := make([]string, 0, len(k.ElementSkip))
	for p := range k.ElementSkip {
		skips = append(skips, p)
	}
	sort.Strings(skips)
	for _, p := range skips {
		if k.ElementSkip[p] == "" {
			gaps = append(gaps, fmt.Sprintf("%s: ElementSkip %s has no reason", k.Name, p))
		}
		named := false
		for _, leaf := range readLeaves {
			if strings.Contains(p, "[]") && covers(p, leaf) {
				named = true
				break
			}
		}
		if !named {
			gaps = append(gaps, fmt.Sprintf("%s: ElementSkip %s is not an element field of the read type", k.Name, p))
		}
	}
	return gaps
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
