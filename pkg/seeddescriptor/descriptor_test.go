package seeddescriptor

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"strings"
	"testing"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/iam"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

func newKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	return key
}

func newPKCS8(t *testing.T) []byte {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(newKey(t))
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	return der
}

func encodePEM(blockType string, der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: der}))
}

func newCSR(t *testing.T) string {
	t.Helper()
	der, err := x509.CreateCertificateRequest(rand.Reader,
		&x509.CertificateRequest{Subject: pkix.Name{CommonName: "admin"}}, newKey(t))
	if err != nil {
		t.Fatalf("create CSR: %v", err)
	}
	return encodePEM("CERTIFICATE REQUEST", der)
}

// validDescriptor declares one object of each kind.
func validDescriptor(t *testing.T) *Descriptor {
	t.Helper()
	return &Descriptor{
		Tenants: []Tenant{{
			TenantID:      "acme",
			Name:          "Acme",
			IsolationType: qrdbsdk.TenantIsolationPrefix,
			AdminUsername: "root",
			AdminCSRPEM:   newCSR(t),
		}},
		Policies: []Policy{{
			TenantID: "acme",
			Name:     "readers",
			Policy: &iam.Policy{
				APIVersion: iam.PolicyYAMLAPIVersion,
				Kind:       "Policy",
				Metadata:   iam.PolicyMetadata{Labels: map[string]string{"team": "ops"}},
				Spec: iam.PolicySpec{
					Subjects: iam.SubjectSelector{Roles: []string{"reader"}},
					Rules: []iam.Rule{{
						Name:      "read",
						Effect:    iam.EffectAllow,
						Actions:   []string{"kv:get"},
						Resources: []string{"*"},
					}},
				},
			},
		}},
		WrappedKeys: []WrappedKey{{
			TenantID:          "acme",
			KeyID:             "data",
			Name:              "data key",
			Algorithm:         "AES-256",
			WrappedKey:        bytes.Repeat([]byte{0xa5}, 60),
			WrappingKeyID:     "wrap",
			WrappingAlgorithm: "AES-GCM",
			SourceKeyID:       "origin",
			SourceVersion:     3,
			Exportable:        true,
		}},
	}
}

func encode(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	return data
}

func TestParse_ReadsEveryField(t *testing.T) {
	want := validDescriptor(t)
	data := encode(t, want)

	got, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if err := got.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if again := encode(t, got); !bytes.Equal(again, data) {
		t.Errorf("parsed descriptor differs:\n got %s\nwant %s", again, data)
	}
	if got.WrappedKeys[0].SourceVersion != 3 || got.Policies[0].Policy.Spec.Rules[0].Name != "read" ||
		got.Tenants[0].AdminCSRPEM != want.Tenants[0].AdminCSRPEM {
		t.Errorf("parsed descriptor lost a field: %+v", got)
	}
}

func TestParse_RefusesUnknownField(t *testing.T) {
	const value = "value-not-to-print"
	for name, tc := range map[string]struct{ doc, field string }{
		"top level":           {`{"private_key":"` + value + `"}`, "/private_key"},
		"tenant password":     {`{"tenants":[{"tenant_id":"a","admin_password":"` + value + `"}]}`, "/tenants/0/admin_password"},
		"tenant invite":       {`{"tenants":[{"tenant_id":"a","invite_expiry_hours":4}]}`, "/tenants/0/invite_expiry_hours"},
		"policy document":     {`{"policies":[{"policy":{"spec":{"token":"` + value + `"}}}]}`, "/policies/0/policy/spec/token"},
		"plain key material":  {`{"wrapped_keys":[{"key_material":"` + value + `"}]}`, "/wrapped_keys/0/key_material"},
		"key attributes":      {`{"wrapped_keys":[{"key_attributes":{"Password":"` + value + `"}}]}`, "/wrapped_keys/0/key_attributes"},
		"other case of field": {`{"Tenants":[]}`, "/Tenants"},
	} {
		t.Run(name, func(t *testing.T) {
			d, err := Parse([]byte(tc.doc))
			var refused *SecretMaterialError
			if !errors.As(err, &refused) {
				t.Fatalf("Parse error = %v, want SecretMaterialError", err)
			}
			if d != nil {
				t.Errorf("Parse returned a descriptor with its error: %+v", d)
			}
			if refused.Field != tc.field {
				t.Errorf("Field = %q, want %q", refused.Field, tc.field)
			}
			if strings.Contains(err.Error(), value) {
				t.Errorf("the error quotes the value: %v", err)
			}
		})
	}
}

func TestParse_RefusesAMalformedDocument(t *testing.T) {
	for name, tc := range map[string]struct{ doc, field string }{
		"empty":           {``, ""},
		"not JSON":        {`tenants: []`, ""},
		"trailing data":   {`{} {}`, ""},
		"wrong type":      {`{"tenants":[{"tenant_id":8675309}]}`, "/tenants/0/tenant_id"},
		"bad base64":      {`{"wrapped_keys":[{"wrapped_key":"8675309!"}]}`, "/wrapped_keys/0/wrapped_key"},
		"field repeated":  {`{"tenants":[{"tenant_id":"a","tenant_id":"b"}]}`, "/tenants/0/tenant_id"},
		"nested repeated": {`{"policies":[{"policy":{"metadata":{"labels":{"a":"1","a":"2"}}}}]}`, "/policies/0/policy/metadata/labels/a"},
	} {
		t.Run(name, func(t *testing.T) {
			d, err := Parse([]byte(tc.doc))
			var invalid *InvalidError
			if !errors.As(err, &invalid) {
				t.Fatalf("Parse error = %v, want InvalidError", err)
			}
			if d != nil {
				t.Errorf("Parse returned a descriptor with its error: %+v", d)
			}
			if invalid.Field != tc.field {
				t.Errorf("Field = %q, want %q", invalid.Field, tc.field)
			}
			if invalid.Cause == nil {
				t.Error("the decoder's error is lost")
			}
			if strings.Contains(err.Error(), "8675309") {
				t.Errorf("the error quotes the value: %v", err)
			}
		})
	}
}

func TestValidate_RefusesPrivateKeyPEM(t *testing.T) {
	pkcs8 := newPKCS8(t)
	keyPEM := encodePEM("PRIVATE KEY", pkcs8)
	sec1, err := x509.MarshalECPrivateKey(newKey(t))
	if err != nil {
		t.Fatalf("marshal SEC 1 key: %v", err)
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate RSA key: %v", err)
	}

	for name, tc := range map[string]struct {
		field string
		put   func(d *Descriptor)
	}{
		"in place of the CSR": {"/tenants/0", func(d *Descriptor) { d.Tenants[0].AdminCSRPEM = keyPEM }},
		"after the CSR":       {"/tenants/0", func(d *Descriptor) { d.Tenants[0].AdminCSRPEM += keyPEM }},
		"tenant name":         {"/tenants/0", func(d *Descriptor) { d.Tenants[0].Name = keyPEM }},
		"enrollment mode": {"/tenants/0", func(d *Descriptor) {
			d.Tenants[0].AdminEnrollment = service.IAMTenantAdminEnrollment(keyPEM)
		}},
		"policy label": {"/policies/0", func(d *Descriptor) { d.Policies[0].Policy.Metadata.Labels["k"] = keyPEM }},
		"policy label name": {"/policies/0", func(d *Descriptor) {
			d.Policies[0].Policy.Metadata.Labels[keyPEM] = "v"
		}},
		"policy match": {"/policies/0", func(d *Descriptor) {
			d.Policies[0].Policy.Spec.Subjects.Match = map[string]interface{}{"a": []interface{}{keyPEM}}
		}},
		"policy condition": {"/policies/0", func(d *Descriptor) {
			d.Policies[0].Policy.Spec.Rules[0].When = []iam.Condition{{Not: &iam.Condition{Expression: keyPEM}}}
		}},
		"encrypted": {"/policies/0", func(d *Descriptor) {
			d.Policies[0].Policy.Metadata.Description = encodePEM("ENCRYPTED PRIVATE KEY", pkcs8)
		}},
		"OpenSSH": {"/wrapped_keys/0", func(d *Descriptor) {
			d.WrappedKeys[0].Name = encodePEM("OPENSSH PRIVATE KEY", pkcs8)
		}},
		"wrapped key in PEM": {"/wrapped_keys/0/wrapped_key", func(d *Descriptor) {
			d.WrappedKeys[0].WrappedKey = []byte(keyPEM)
		}},
		"wrapped key in PKCS #8": {"/wrapped_keys/0/wrapped_key", func(d *Descriptor) {
			d.WrappedKeys[0].WrappedKey = pkcs8
		}},
		"wrapped key in PKCS #1": {"/wrapped_keys/0/wrapped_key", func(d *Descriptor) {
			d.WrappedKeys[0].WrappedKey = x509.MarshalPKCS1PrivateKey(rsaKey)
		}},
		"wrapped key in SEC 1": {"/wrapped_keys/0/wrapped_key", func(d *Descriptor) {
			d.WrappedKeys[0].WrappedKey = sec1
		}},
	} {
		t.Run(name, func(t *testing.T) {
			d := validDescriptor(t)
			tc.put(d)
			parsed, err := Parse(encode(t, d))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}

			err = parsed.Validate()
			var refused *SecretMaterialError
			if !errors.As(err, &refused) {
				t.Fatalf("Validate error = %v, want SecretMaterialError", err)
			}
			if refused.Field != tc.field {
				t.Errorf("Field = %q, want %q", refused.Field, tc.field)
			}
			if strings.Contains(err.Error(), "BEGIN") {
				t.Errorf("the error quotes the key: %v", err)
			}
		})
	}
}

func TestValidate_RefusesInviteEnrolment(t *testing.T) {
	for _, mode := range []service.IAMTenantAdminEnrollment{service.IAMTenantAdminEnrollInvite, "password"} {
		for _, csr := range []string{"", newCSR(t)} {
			d := validDescriptor(t)
			d.Tenants[0].AdminEnrollment = mode
			d.Tenants[0].AdminCSRPEM = csr
			var invalid *InvalidError
			if err := d.Validate(); !errors.As(err, &invalid) {
				t.Fatalf("mode %q: Validate error = %v, want InvalidError", mode, err)
			}
			if want := "/tenants/0/admin_enrollment"; invalid.Field != want {
				t.Errorf("mode %q: Field = %q, want %q", mode, invalid.Field, want)
			}
		}
	}

	d := validDescriptor(t)
	d.Tenants[0].AdminEnrollment = service.IAMTenantAdminEnrollCert
	if err := d.Validate(); err != nil {
		t.Errorf("cert enrollment is refused: %v", err)
	}
}

func TestValidate_RefusesWhatTheOperationWouldRefuse(t *testing.T) {
	for name, tc := range map[string]struct {
		field string
		edit  func(d *Descriptor)
	}{
		"nothing declared":        {"", func(d *Descriptor) { *d = Descriptor{} }},
		"tenant without id":       {"/tenants/0", func(d *Descriptor) { d.Tenants[0].TenantID = "" }},
		"tenant without CSR":      {"/tenants/0", func(d *Descriptor) { d.Tenants[0].AdminCSRPEM = "" }},
		"tenant with a bad CSR":   {"/tenants/0", func(d *Descriptor) { d.Tenants[0].AdminCSRPEM = "csr" }},
		"tenant isolation":        {"/tenants/0", func(d *Descriptor) { d.Tenants[0].IsolationType = "" }},
		"tenant twice":            {"/tenants/1", func(d *Descriptor) { d.Tenants = append(d.Tenants, d.Tenants[0]) }},
		"policy without tenant":   {"/policies/0/tenant_id", func(d *Descriptor) { d.Policies[0].TenantID = "" }},
		"policy without document": {"/policies/0/policy", func(d *Descriptor) { d.Policies[0].Policy = nil }},
		"policy of another apiVersion": {"/policies/0/policy/apiVersion", func(d *Descriptor) {
			d.Policies[0].Policy.APIVersion = "v1"
		}},
		"policy without rules":   {"/policies/0/policy", func(d *Descriptor) { d.Policies[0].Policy.Spec.Rules = nil }},
		"policy without a name":  {"/policies/0/policy", func(d *Descriptor) { d.Policies[0].Name = "" }},
		"policy of another name": {"/policies/0/name", func(d *Descriptor) { d.Policies[0].Policy.Metadata.Name = "writers" }},
		"policy of another tenant": {"/policies/0/policy/metadata/tenant", func(d *Descriptor) {
			d.Policies[0].Policy.Metadata.Tenant = "globex"
		}},
		"policy twice, named by the document": {"/policies/1", func(d *Descriptor) {
			doc := *d.Policies[0].Policy
			doc.Metadata.Name = d.Policies[0].Name
			d.Policies = append(d.Policies, Policy{TenantID: "acme", Policy: &doc})
		}},
		"key without tenant":             {"/wrapped_keys/0/tenant_id", func(d *Descriptor) { d.WrappedKeys[0].TenantID = "" }},
		"key without id":                 {"/wrapped_keys/0/key_id", func(d *Descriptor) { d.WrappedKeys[0].KeyID = "" }},
		"key without algorithm":          {"/wrapped_keys/0/algorithm", func(d *Descriptor) { d.WrappedKeys[0].Algorithm = "" }},
		"key without material":           {"/wrapped_keys/0/wrapped_key", func(d *Descriptor) { d.WrappedKeys[0].WrappedKey = nil }},
		"key without wrapping key":       {"/wrapped_keys/0/wrapping_key_id", func(d *Descriptor) { d.WrappedKeys[0].WrappingKeyID = "" }},
		"key without wrapping algorithm": {"/wrapped_keys/0/wrapping_algorithm", func(d *Descriptor) { d.WrappedKeys[0].WrappingAlgorithm = "" }},
		"key twice":                      {"/wrapped_keys/1", func(d *Descriptor) { d.WrappedKeys = append(d.WrappedKeys, d.WrappedKeys[0]) }},
		"unsearchable": {"/policies/0", func(d *Descriptor) {
			d.Policies[0].Policy.Spec.Subjects.Match = map[string]interface{}{"a": make(chan int)}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			d := validDescriptor(t)
			tc.edit(d)
			err := d.Validate()
			var invalid *InvalidError
			if !errors.As(err, &invalid) {
				t.Fatalf("Validate error = %v, want InvalidError", err)
			}
			if invalid.Field != tc.field {
				t.Errorf("Field = %q, want %q", invalid.Field, tc.field)
			}
		})
	}

	var none *Descriptor
	if err := none.Validate(); err == nil {
		t.Error("a nil descriptor is accepted")
	}
}

func TestValidate_KeepsTheCauseAndTheDocument(t *testing.T) {
	d := validDescriptor(t)
	d.Tenants[0].AdminCSRPEM = ""
	var cause *service.ProvisionAdminCSRRequiredError
	if err := d.Validate(); !errors.As(err, &cause) {
		t.Errorf("Validate error = %v, want it to wrap ProvisionAdminCSRRequiredError", err)
	}

	d = validDescriptor(t)
	before := encode(t, d)
	if err := d.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if after := encode(t, d); !bytes.Equal(before, after) {
		t.Errorf("Validate changed the descriptor:\n got %s\nwant %s", after, before)
	}
}

func TestValidate_SameNameInTwoTenants(t *testing.T) {
	d := validDescriptor(t)
	policy, key := d.Policies[0], d.WrappedKeys[0]
	policy.TenantID, key.TenantID = "globex", "globex"
	d.Policies = append(d.Policies, policy)
	d.WrappedKeys = append(d.WrappedKeys, key)
	if err := d.Validate(); err != nil {
		t.Errorf("objects of two tenants are taken for one: %v", err)
	}
}

func TestErrors_NameTheirSubject(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{&SecretMaterialError{Field: "/a", Reason: "r"}, `seed descriptor: "/a" is refused: r`},
		{&InvalidError{Reason: "r"}, `seed descriptor: r`},
		{&InvalidError{Field: "/a", Reason: "r"}, `seed descriptor: "/a": r`},
		{&UnsignedError{}, `seed descriptor: it is not signed`},
		{&UntrustedSignerError{}, `seed descriptor: its signature does not verify under the trusted signing key`},
		{&UntrustedSignerError{KeyID: "k"}, `seed descriptor: its signature does not verify under the trusted signing key (it claims key "k")`},
		{&ConflictError{Kind: "tenant", TenantID: "acme"}, `seed descriptor: tenant "acme" already exists with other content`},
		{&ConflictError{Kind: "policy", TenantID: "acme", Name: "p"}, `seed descriptor: policy "p" of tenant "acme" already exists with other content`},
	} {
		if got := tc.err.Error(); got != tc.want {
			t.Errorf("Error() = %q, want %q", got, tc.want)
		}
	}
}
