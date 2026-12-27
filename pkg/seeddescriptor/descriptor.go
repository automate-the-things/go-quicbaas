// Package seeddescriptor defines the seed descriptor: a signed document that
// declares the tenants, policies and wrapped keys a new node is brought to
// after first boot.
//
// The descriptor never holds a secret or a key. A key arrives only wrapped, an
// administrator only as a certificate signing request, and no type here has a
// field for a private key, plain key material, a password or a token. Parse
// refuses a field outside the schema and Validate refuses a private key in any
// field.
package seeddescriptor

import (
	"crypto/x509"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"regexp"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// Descriptor is the declared state of a new node.
type Descriptor struct {
	// Tenants are the tenants to provision, each with its first administrator.
	Tenants []Tenant `json:"tenants,omitempty"`

	// Policies are the authorization policies to apply.
	Policies []Policy `json:"policies,omitempty"`

	// WrappedKeys are the keys to import, each wrapped under a key the node
	// can already use.
	WrappedKeys []WrappedKey `json:"wrapped_keys,omitempty"`
}

// Tenant declares one tenant. Its fields are those of
// service.IAMProvisionTenantRequest in cert mode: there is no invite expiry,
// because an invite returns a one-time token.
type Tenant struct {
	// TenantID is the tenant's id. Required.
	TenantID string `json:"tenant_id"`

	// Name is the human-readable tenant name. Empty defaults to TenantID.
	Name string `json:"name,omitempty"`

	// IsolationType is the tenant isolation strategy, with the default and
	// the refusals of service.IAMProvisionTenantRequest.
	IsolationType qrdbsdk.TenantIsolationType `json:"isolation_type,omitempty"`

	// AdminUsername is the tenant admin's login name. Empty defaults to
	// "admin".
	AdminUsername string `json:"admin_username,omitempty"`

	// AdminEnrollment is the admin credential path. Only
	// service.IAMTenantAdminEnrollCert, the default, is accepted.
	AdminEnrollment service.IAMTenantAdminEnrollment `json:"admin_enrollment,omitempty"`

	// AdminCSRPEM is the admin's PEM-encoded certificate signing request.
	// Required. The private key stays with the admin.
	AdminCSRPEM string `json:"admin_csr_pem"`
}

// Policy declares one authorization policy of a tenant.
type Policy struct {
	// TenantID is the owning tenant. Required.
	TenantID string `json:"tenant_id"`

	// Name is the name the policy is stored under. Empty keeps the document's
	// own metadata.name; otherwise the document may not name another policy.
	Name string `json:"name,omitempty"`

	// Policy is the policy document. Required.
	Policy *iam.Policy `json:"policy"`
}

// WrappedKey declares one key to import. Its fields are those of
// service.UnwrapKeyRequest, with the owning tenant, and with Exportable in
// place of the go-xkms key attributes: those have fields for a password and for
// data to seal, and the import reads only the exportable flag.
type WrappedKey struct {
	// TenantID is the tenant that owns the key and the wrapping key. Required.
	TenantID string `json:"tenant_id"`

	// KeyID is the id of the imported key. Required.
	KeyID string `json:"key_id"`

	// Name is the name of the imported key.
	Name string `json:"name,omitempty"`

	// Algorithm is the algorithm of the wrapped key. Required.
	Algorithm string `json:"algorithm"`

	// WrappedKey is the key material, encrypted under WrappingKeyID. Required.
	WrappedKey []byte `json:"wrapped_key"`

	// WrappingKeyID is the key that unwraps it. Required.
	WrappingKeyID string `json:"wrapping_key_id"`

	// WrappingAlgorithm is the algorithm it is wrapped with. Required.
	WrappingAlgorithm string `json:"wrapping_algorithm"`

	// SourceKeyID is the id the key was exported under, which the wrapping
	// authenticates. Empty means KeyID.
	SourceKeyID string `json:"source_key_id,omitempty"`

	// SourceVersion is the version of the key that was exported.
	SourceVersion uint64 `json:"source_version,omitempty"`

	// Exportable lets the imported key be exported again, wrapped.
	Exportable bool `json:"exportable,omitempty"`
}

// Parse decodes a descriptor from JSON. A field outside the schema is refused
// with a SecretMaterialError. Field names match by exact case and may not
// repeat, so the document cannot hold a value the decoded descriptor does not
// show. Parse checks the form only: call Validate on its result.
func Parse(data []byte) (*Descriptor, error) {
	var d Descriptor
	err := json.Unmarshal(data, &d, json.RejectUnknownMembers(true))
	if err == nil {
		return &d, nil
	}

	var semantic *json.SemanticError
	if errors.As(err, &semantic) {
		field := string(semantic.JSONPointer)
		if errors.Is(err, json.ErrUnknownName) {
			return nil, &SecretMaterialError{Field: field, Reason: "the schema has no such field"}
		}
		// The decoder's message may quote the value, so it is not repeated.
		return nil, &InvalidError{Field: field, Reason: "the value does not fit the field", Cause: err}
	}
	if errors.Is(err, jsontext.ErrDuplicateName) {
		var syntactic *jsontext.SyntacticError
		field := ""
		if errors.As(err, &syntactic) {
			field = string(syntactic.JSONPointer)
		}
		return nil, &InvalidError{Field: field, Reason: "the field is given twice", Cause: err}
	}
	return nil, &InvalidError{Reason: "it is not one JSON document", Cause: err}
}

// Validate refuses a descriptor that holds a private key, that declares an
// object the operation it feeds would refuse, that declares one object twice,
// or that declares nothing.
func (d *Descriptor) Validate() error {
	if d == nil || len(d.Tenants)+len(d.Policies)+len(d.WrappedKeys) == 0 {
		return &InvalidError{Reason: "it declares nothing"}
	}
	// Every object is searched for a private key before any other check, so
	// no other refusal can quote one.
	if err := d.refusePrivateKeys(); err != nil {
		return err
	}

	seen := make(map[objectKey]struct{})
	for i := range d.Tenants {
		field := fmt.Sprintf("/tenants/%d", i)
		if err := d.Tenants[i].validate(field); err != nil {
			return err
		}
		if err := declareOnce(seen, field, objectKey{kind: "tenant", tenant: d.Tenants[i].TenantID}); err != nil {
			return err
		}
	}
	for i := range d.Policies {
		field := fmt.Sprintf("/policies/%d", i)
		name, err := d.Policies[i].validate(field)
		if err != nil {
			return err
		}
		if err := declareOnce(seen, field, objectKey{kind: "policy", tenant: d.Policies[i].TenantID, name: name}); err != nil {
			return err
		}
	}
	for i := range d.WrappedKeys {
		field := fmt.Sprintf("/wrapped_keys/%d", i)
		key := &d.WrappedKeys[i]
		if err := key.validate(field); err != nil {
			return err
		}
		if err := declareOnce(seen, field, objectKey{kind: "key", tenant: key.TenantID, name: key.KeyID}); err != nil {
			return err
		}
	}
	return nil
}

// objectKey identifies a declared object.
type objectKey struct{ kind, tenant, name string }

// declareOnce records key and refuses one that is already recorded.
func declareOnce(seen map[objectKey]struct{}, field string, key objectKey) error {
	if _, dup := seen[key]; dup {
		return &InvalidError{Field: field, Reason: "the " + key.kind + " is declared twice"}
	}
	seen[key] = struct{}{}
	return nil
}

// validate refuses a tenant that tenant provisioning would refuse, or that is
// not in cert mode.
func (t *Tenant) validate(field string) error {
	if t.AdminEnrollment != "" && t.AdminEnrollment != service.IAMTenantAdminEnrollCert {
		return &InvalidError{
			Field:  field + "/admin_enrollment",
			Reason: "only cert enrollment is accepted: an invite returns a one-time token",
		}
	}
	req := service.IAMProvisionTenantRequest{
		TenantID:        t.TenantID,
		Name:            t.Name,
		IsolationType:   t.IsolationType,
		AdminUsername:   t.AdminUsername,
		AdminEnrollment: service.IAMTenantAdminEnrollCert,
		AdminCSRPEM:     t.AdminCSRPEM,
	}
	if err := req.Validate(); err != nil {
		return &InvalidError{Field: field, Reason: err.Error(), Cause: err}
	}
	return nil
}

// validate refuses a policy that policy apply would refuse, and returns the
// name it is stored under.
func (p *Policy) validate(field string) (string, error) {
	if p.TenantID == "" {
		return "", &InvalidError{Field: field + "/tenant_id", Reason: "it is required"}
	}
	if p.Policy == nil {
		return "", &InvalidError{Field: field + "/policy", Reason: "it is required"}
	}
	// The name and tenant defaults of policy apply are filled in on a copy.
	doc := *p.Policy
	if err := iam.CheckPolicyName(&doc, p.Name); err != nil {
		return "", &InvalidError{Field: field + "/name", Reason: err.Error(), Cause: err}
	}
	if doc.Metadata.Tenant == "" {
		doc.Metadata.Tenant = p.TenantID
	}
	if doc.Metadata.Tenant != p.TenantID {
		return "", &InvalidError{Field: field + "/policy/metadata/tenant", Reason: "it names another tenant than tenant_id"}
	}
	if err := iam.CheckPolicyAPIVersion(doc.APIVersion); err != nil {
		return "", &InvalidError{Field: field + "/policy/apiVersion", Reason: err.Error(), Cause: err}
	}
	if err := doc.Validate(); err != nil {
		return "", &InvalidError{Field: field + "/policy", Reason: err.Error(), Cause: err}
	}
	return doc.Metadata.Name, nil
}

// validate refuses a wrapped key with a required field missing.
func (k *WrappedKey) validate(field string) error {
	for _, required := range []struct {
		name  string
		empty bool
	}{
		{"tenant_id", k.TenantID == ""},
		{"key_id", k.KeyID == ""},
		{"algorithm", k.Algorithm == ""},
		{"wrapped_key", len(k.WrappedKey) == 0},
		{"wrapping_key_id", k.WrappingKeyID == ""},
		{"wrapping_algorithm", k.WrappingAlgorithm == ""},
	} {
		if required.empty {
			return &InvalidError{Field: field + "/" + required.name, Reason: "it is required"}
		}
	}
	return nil
}

// privateKeyPEM matches the first line of a PEM private key of any kind,
// encrypted ones included: a key arrives only wrapped by a key of the node.
var privateKeyPEM = regexp.MustCompile(`(?i)-----BEGIN [^-]*PRIVATE KEY`)

// refusePrivateKeys searches every field of every declared object for a
// private key.
func (d *Descriptor) refusePrivateKeys() error {
	for i := range d.Tenants {
		if err := refusePrivateKeyPEM(fmt.Sprintf("/tenants/%d", i), &d.Tenants[i]); err != nil {
			return err
		}
	}
	for i := range d.Policies {
		if err := refusePrivateKeyPEM(fmt.Sprintf("/policies/%d", i), &d.Policies[i]); err != nil {
			return err
		}
	}
	for i := range d.WrappedKeys {
		field := fmt.Sprintf("/wrapped_keys/%d", i)
		if err := refusePrivateKeyPEM(field, &d.WrappedKeys[i]); err != nil {
			return err
		}
		// The wrapped key is bytes, which JSON shows in base64.
		if isPrivateKey(d.WrappedKeys[i].WrappedKey) {
			return &SecretMaterialError{Field: field + "/wrapped_key", Reason: "it holds a private key that is not wrapped"}
		}
	}
	return nil
}

// refusePrivateKeyPEM searches the JSON form of object, which holds every
// string of it, map keys included. A PEM header has no character JSON escapes.
func refusePrivateKeyPEM(field string, object any) error {
	text, err := json.Marshal(object)
	if err != nil {
		return &InvalidError{Field: field, Reason: "it cannot be searched for a private key", Cause: err}
	}
	if privateKeyPEM.Match(text) {
		return &SecretMaterialError{Field: field, Reason: "it holds a PEM private key"}
	}
	return nil
}

// isPrivateKey reports whether material is a private key in the clear, in PEM
// or DER. A raw symmetric key has no form to tell it by: unwrapping it fails.
func isPrivateKey(material []byte) bool {
	if privateKeyPEM.Match(material) {
		return true
	}
	if _, err := x509.ParsePKCS8PrivateKey(material); err == nil {
		return true
	}
	if _, err := x509.ParsePKCS1PrivateKey(material); err == nil {
		return true
	}
	_, err := x509.ParseECPrivateKey(material)
	return err == nil
}
