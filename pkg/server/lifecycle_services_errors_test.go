package server

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"

	xkmssdk "github.com/jeremyhahn/go-xkms/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
)

// TestLifecycleServicesErrors_NameTheirCause: each service plane error
// names what failed and unwraps to its cause.
func TestLifecycleServicesErrors_NameTheirCause(t *testing.T) {
	cause := errors.New("disk full")
	cases := []struct {
		name string
		err  error
		want []string
	}{
		{"issuer record", &ServiceGrantIssuerRecordError{Issuer: "abc", Cause: cause}, []string{"issuer record abc", "disk full"}},
		{"issuer id", &ServiceGrantIssuerError{Cause: cause}, []string{"issuer ID", "disk full"}},
		{"ca key", &ServiceGrantCAKeyError{KeyType: "dsa"}, []string{"dsa key is not supported"}},
		{"no node recorded", &ServiceNodeUnreachableError{Tenant: "acme", Name: "web"}, []string{"acme/web", "no owning node agent"}},
		{"other node", &ServiceNodeUnreachableError{Tenant: "acme", Name: "web", Node: "n2", Local: "n1"}, []string{`"n2"`, `"n1"`}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, w := range tc.want {
				if !strings.Contains(tc.err.Error(), w) {
					t.Errorf("%q does not name %q", tc.err.Error(), w)
				}
			}
		})
	}
	if !errors.Is(&ServiceGrantIssuerRecordError{Issuer: "abc", Cause: cause}, cause) {
		t.Error("ServiceGrantIssuerRecordError does not unwrap to its cause")
	}
	if !errors.Is(&ServiceGrantIssuerError{Cause: cause}, cause) {
		t.Error("ServiceGrantIssuerError does not unwrap to its cause")
	}
}

// selfSigned answers a certificate signed by key, with serial.
func selfSigned(t *testing.T, key crypto.Signer, serial *big.Int) *x509.Certificate {
	t.Helper()
	tpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "ca"},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

// TestLifecycleServicesSignedBy: signedBy checks the signature for each
// supported key type and refuses a nil certificate, another key and an
// unsupported key type.
func TestLifecycleServicesSignedBy(t *testing.T) {
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rk, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	_, ed, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	other, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []crypto.Signer{ec, rk, ed} {
		cert := selfSigned(t, key, big.NewInt(7))
		if !signedBy(cert, key.Public()) {
			t.Errorf("%T: a certificate the key signed is refused", key)
		}
		if signedBy(cert, other.Public()) {
			t.Errorf("%T: a certificate another key signed is accepted", key)
		}
	}
	if signedBy(nil, ec.Public()) {
		t.Error("a nil certificate is accepted")
	}
	if signedBy(selfSigned(t, ec, big.NewInt(1)), "not a key") {
		t.Error("an unsupported key type is accepted")
	}
}

// recordGuard answers a fixed Create result.
type recordGuard struct {
	created bool
	err     error
}

func (g *recordGuard) Create(context.Context, string, []byte) (bool, error) {
	return g.created, g.err
}
func (g *recordGuard) Swap(context.Context, string, []byte, []byte) (bool, error) {
	return false, nil
}
func (g *recordGuard) Delete(context.Context, string, []byte) (bool, error) { return false, nil }

// recordKV answers a fixed Get result.
type recordKV struct {
	held []byte
	err  error
}

func (r *recordKV) Get(context.Context, string) ([]byte, error) { return r.held, r.err }
func (r *recordKV) Scan(context.Context, string, func(string, []byte) error) error {
	return nil
}
func (r *recordKV) Delete(context.Context, string) error { return nil }

// TestLifecycleServicesIssuerRecord_ErrorPaths covers recording an issuer:
// no guard, an unencodable key, a failed create, a failed read of a held
// record, a different key held, the same key held, and a repeat.
func TestLifecycleServicesIssuerRecord_ErrorPaths(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(key.Public())
	if err != nil {
		t.Fatal(err)
	}
	other, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherDER, err := x509.MarshalPKIXPublicKey(other.Public())
	if err != nil {
		t.Fatal(err)
	}
	boom := errors.New("raft unavailable")
	cases := []struct {
		name    string
		guard   serviceplane.Guard
		kv      serviceplane.Reader
		pub     crypto.PublicKey
		wantErr any
	}{
		{name: "no guard", pub: key.Public()},
		{name: "created", guard: &recordGuard{created: true}, pub: key.Public()},
		{name: "same key held", guard: &recordGuard{}, kv: &recordKV{held: der}, pub: key.Public()},
		{name: "unencodable key", guard: &recordGuard{}, pub: "not a key", wantErr: new(*ServiceGrantIssuerError)},
		{name: "create fails", guard: &recordGuard{err: boom}, pub: key.Public(), wantErr: new(*ServiceGrantIssuerRecordError)},
		{name: "read fails", guard: &recordGuard{}, kv: &recordKV{err: boom}, pub: key.Public(), wantErr: new(*ServiceGrantIssuerRecordError)},
		{name: "different key held", guard: &recordGuard{}, kv: &recordKV{held: otherDER}, pub: key.Public(), wantErr: new(*ServiceGrantIssuerRecordError)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			set := &serviceGrantIssuers{
				byID:     map[string]xkmssdk.TrustedCA{},
				recorded: map[string]crypto.PublicKey{},
				guard:    tc.guard,
				kv:       tc.kv,
			}
			err := set.record(context.Background(), "issuer-1", tc.pub)
			if tc.wantErr == nil {
				if err != nil {
					t.Fatalf("record: %v", err)
				}
				if tc.guard != nil {
					if _, ok := set.recorded["issuer-1"]; !ok {
						t.Fatal("the issuer is not marked recorded")
					}
					// A recorded issuer is not written again.
					set.guard = &recordGuard{err: boom}
					if err := set.record(context.Background(), "issuer-1", tc.pub); err != nil {
						t.Fatalf("repeat record: %v", err)
					}
				}
				return
			}
			if !errors.As(err, tc.wantErr) {
				t.Fatalf("record: err = %v, want %T", err, tc.wantErr)
			}
			if _, ok := set.recorded["issuer-1"]; ok {
				t.Fatal("a failed record marked the issuer recorded")
			}
		})
	}
}

// TestLifecycleServicesRetainServiceGrantCA_RefusesNil: a nil CA is refused.
func TestLifecycleServicesRetainServiceGrantCA_RefusesNil(t *testing.T) {
	if err := (&Server{}).RetainServiceGrantCA(context.Background(), nil); !errors.Is(err, errServiceGrantNoCA) {
		t.Fatalf("RetainServiceGrantCA(nil) = %v, want errServiceGrantNoCA", err)
	}
}

// TestLifecycleServicesSerialText: serialText answers the hex serial, or
// none when there is no certificate or serial.
func TestLifecycleServicesSerialText(t *testing.T) {
	if got := serialText(nil); got != "none" {
		t.Errorf("serialText(nil) = %q", got)
	}
	if got := serialText(&x509.Certificate{}); got != "none" {
		t.Errorf("serialText(no serial) = %q", got)
	}
	if got := serialText(&x509.Certificate{SerialNumber: big.NewInt(255)}); got != "ff" {
		t.Errorf("serialText(255) = %q", got)
	}
}
