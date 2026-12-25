// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

package config

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tcgTestCert is a certificate and its key, so it can sign a child.
type tcgTestCert struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

// newTCGTestCert issues a certificate with subject (cn, org). A nil parent
// makes it self-signed.
func newTCGTestCert(t *testing.T, cn, org string, isCA bool, parent *tcgTestCert) *tcgTestCert {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	subject := pkix.Name{CommonName: cn}
	if org != "" {
		subject.Organization = []string{org}
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               subject,
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		BasicConstraintsValid: true,
		IsCA:                  isCA,
	}
	if isCA {
		tmpl.KeyUsage = x509.KeyUsageCertSign | x509.KeyUsageCRLSign
	} else {
		tmpl.KeyUsage = x509.KeyUsageDigitalSignature
	}
	signerCert, signerKey := tmpl, key
	if parent != nil {
		signerCert, signerKey = parent.cert, parent.key
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, signerCert, &key.PublicKey, signerKey)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return &tcgTestCert{
		cert: cert,
		key:  key,
		pem:  pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
	}
}

// writeTCGTestFile writes data to a new file in dir and returns its path.
func writeTCGTestFile(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	require.NoError(t, os.WriteFile(path, data, 0o600))
	return path
}

// tcgValidatableConfig is cfg with its storage directories under a temp dir,
// so Validate reports the ca section alone.
func tcgValidatableConfig(t *testing.T, cfg *Config) *Config {
	t.Helper()
	dir := t.TempDir()
	cfg.Storage.DataDir = dir
	cfg.Storage.WALDir = filepath.Join(dir, "wal")
	return cfg
}

func TestLoad_CATCGTrustAnchors_FileAndEnv(t *testing.T) {
	dir := t.TempDir()
	manufacturer := newTCGTestCert(t, "TPM Manufacturer Root", "Example TPM Vendor", true, nil)
	issuer := newTCGTestCert(t, "Platform EK Issuer", "QuicBaaS", true, manufacturer)
	platformRoot := newTCGTestCert(t, "QuicBaaS Root CA", "QuicBaaS", true, nil)
	manufacturerPath := writeTCGTestFile(t, dir, "manufacturer.pem", manufacturer.pem)
	issuerPath := writeTCGTestFile(t, dir, "ek-issuer.pem", issuer.pem)
	rootPath := writeTCGTestFile(t, dir, "root.pem", platformRoot.pem)

	writeConfig := func(t *testing.T, paths ...string) string {
		t.Helper()
		yaml := "ca:\n  tcg:\n    trust_anchor_paths:\n"
		for _, p := range paths {
			yaml += "      - \"" + p + "\"\n"
		}
		return writeTCGTestFile(t, t.TempDir(), "config.yaml", []byte(yaml))
	}

	t.Run("defaults name no anchor", func(t *testing.T) {
		assert.Empty(t, Default().CA.TCG.TrustAnchorPaths)
	})

	t.Run("file", func(t *testing.T) {
		cfg, err := LoadFromFile(writeConfig(t, manufacturerPath, issuerPath))
		require.NoError(t, err)
		assert.Equal(t, []string{manufacturerPath, issuerPath}, cfg.CA.TCG.TrustAnchorPaths)
		require.NoError(t, Validate(tcgValidatableConfig(t, cfg)))
	})

	t.Run("environment overrides file", func(t *testing.T) {
		t.Setenv("QUICBAAS_CA_TCG_TRUST_ANCHOR_PATHS", " "+issuerPath+" , "+manufacturerPath)
		cfg, err := LoadFromFile(writeConfig(t, manufacturerPath))
		require.NoError(t, err)
		assert.Equal(t, []string{issuerPath, manufacturerPath}, cfg.CA.TCG.TrustAnchorPaths)
	})

	t.Run("environment without file", func(t *testing.T) {
		t.Setenv("QUICBAAS_CA_TCG_TRUST_ANCHOR_PATHS", manufacturerPath)
		cfg, err := LoadFromFile(filepath.Join(t.TempDir(), "missing.yaml"))
		require.NoError(t, err)
		assert.Equal(t, []string{manufacturerPath}, cfg.CA.TCG.TrustAnchorPaths)
	})

	t.Run("empty entry from environment is refused", func(t *testing.T) {
		t.Setenv("QUICBAAS_CA_TCG_TRUST_ANCHOR_PATHS", manufacturerPath+",")
		cfg, err := LoadFromFile(filepath.Join(t.TempDir(), "missing.yaml"))
		require.NoError(t, err)
		assert.Equal(t, []string{manufacturerPath, ""}, cfg.CA.TCG.TrustAnchorPaths)
		err = Validate(tcgValidatableConfig(t, cfg))
		require.ErrorIs(t, err, ErrTCGAnchorUnreadable)
	})

	t.Run("platform root from file is refused", func(t *testing.T) {
		cfg, err := LoadFromFile(writeConfig(t, manufacturerPath, rootPath))
		require.NoError(t, err)
		err = Validate(tcgValidatableConfig(t, cfg))
		require.ErrorIs(t, err, ErrTCGAnchorIsPlatformRoot)
		assert.Contains(t, err.Error(), "ca.tcg.trust_anchor_paths[1]")
	})

	t.Run("platform root from environment is refused", func(t *testing.T) {
		t.Setenv("QUICBAAS_CA_TCG_TRUST_ANCHOR_PATHS", rootPath)
		cfg, err := LoadFromFile(writeConfig(t, manufacturerPath))
		require.NoError(t, err)
		err = Validate(tcgValidatableConfig(t, cfg))
		require.ErrorIs(t, err, ErrTCGAnchorIsPlatformRoot)
		assert.Contains(t, err.Error(), "ca.tcg.trust_anchor_paths[0]")
	})

	t.Run("clone does not share the list", func(t *testing.T) {
		cfg := Default()
		cfg.CA.TCG.TrustAnchorPaths = []string{manufacturerPath}
		clone := cfg.Clone()
		clone.CA.TCG.TrustAnchorPaths[0] = rootPath
		assert.Equal(t, []string{manufacturerPath}, cfg.CA.TCG.TrustAnchorPaths)
	})
}

func TestValidateCA_TCGTrustAnchors(t *testing.T) {
	dir := t.TempDir()
	manufacturer := newTCGTestCert(t, "TPM Manufacturer Root", "Example TPM Vendor", true, nil)
	ekIssuer := newTCGTestCert(t, "Platform EK Issuer", "QuicBaaS", true, manufacturer)
	leaf := newTCGTestCert(t, "TPM Manufacturer Leaf", "Example TPM Vendor", false, manufacturer)
	defaultRoot := newTCGTestCert(t, "QuicBaaS Root CA", "QuicBaaS", true, nil)
	customRoot := newTCGTestCert(t, "Acme Platform Root", "Acme", true, nil)
	noOrgRoot := newTCGTestCert(t, "Acme Platform Root", "", true, nil)
	keyBlock := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: []byte{1, 2, 3}})
	badCert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte{1, 2, 3}})

	bundle := func(certs ...*tcgTestCert) []byte {
		var out []byte
		for _, c := range certs {
			out = append(out, c.pem...)
		}
		return out
	}

	tests := []struct {
		name      string
		files     map[string][]byte // written to dir; a path not in it is not written
		paths     []string
		rootCN    string
		rootOrg   string
		wantErr   error
		wantField string
	}{
		{
			name:      "unreadable path",
			paths:     []string{"missing.pem"},
			wantErr:   ErrTCGAnchorUnreadable,
			wantField: "ca.tcg.trust_anchor_paths[0]",
		},
		{
			name:      "empty path",
			paths:     []string{""},
			wantErr:   ErrTCGAnchorUnreadable,
			wantField: "ca.tcg.trust_anchor_paths[0]",
		},
		{
			name:      "no certificate",
			files:     map[string][]byte{"text.pem": []byte("not a certificate\n")},
			paths:     []string{"text.pem"},
			wantErr:   ErrTCGAnchorNoCertificate,
			wantField: "ca.tcg.trust_anchor_paths[0]",
		},
		{
			name:      "block that is not a certificate",
			files:     map[string][]byte{"m.pem": manufacturer.pem, "key.pem": keyBlock},
			paths:     []string{"m.pem", "key.pem"},
			wantErr:   ErrTCGAnchorNoCertificate,
			wantField: "ca.tcg.trust_anchor_paths[1]",
		},
		{
			name:      "certificate that does not parse",
			files:     map[string][]byte{"bad.pem": badCert},
			paths:     []string{"bad.pem"},
			wantErr:   ErrTCGAnchorNoCertificate,
			wantField: "ca.tcg.trust_anchor_paths[0]",
		},
		{
			name:      "non-CA certificate",
			files:     map[string][]byte{"leaf.pem": leaf.pem},
			paths:     []string{"leaf.pem"},
			wantErr:   ErrTCGAnchorNotCA,
			wantField: "ca.tcg.trust_anchor_paths[0]",
		},
		{
			name:      "self-signed go-quicbaas root, default subject",
			files:     map[string][]byte{"root.pem": defaultRoot.pem},
			paths:     []string{"root.pem"},
			wantErr:   ErrTCGAnchorIsPlatformRoot,
			wantField: "ca.tcg.trust_anchor_paths[0]",
		},
		{
			name:      "self-signed go-quicbaas root, configured subject",
			files:     map[string][]byte{"root.pem": customRoot.pem},
			paths:     []string{"root.pem"},
			rootCN:    "Acme Platform Root",
			rootOrg:   "Acme",
			wantErr:   ErrTCGAnchorIsPlatformRoot,
			wantField: "ca.tcg.trust_anchor_paths[0]",
		},
		{
			name:      "default root subject refused under a configured subject",
			files:     map[string][]byte{"root.pem": defaultRoot.pem},
			paths:     []string{"root.pem"},
			rootCN:    "Acme Platform Root",
			rootOrg:   "Acme",
			wantErr:   ErrTCGAnchorIsPlatformRoot,
			wantField: "ca.tcg.trust_anchor_paths[0]",
		},
		{
			name:      "go-quicbaas root inside a bundle",
			files:     map[string][]byte{"bundle.pem": bundle(manufacturer, defaultRoot)},
			paths:     []string{"bundle.pem"},
			wantErr:   ErrTCGAnchorIsPlatformRoot,
			wantField: "ca.tcg.trust_anchor_paths[0]",
		},
		{
			name:  "manufacturer root accepted",
			files: map[string][]byte{"m.pem": manufacturer.pem},
			paths: []string{"m.pem"},
		},
		{
			name:  "manufacturer root and platform EK-issuer intermediate accepted",
			files: map[string][]byte{"bundle.pem": bundle(manufacturer, ekIssuer)},
			paths: []string{"bundle.pem"},
		},
		{
			name:  "custom-subject root accepted under the default subject",
			files: map[string][]byte{"root.pem": customRoot.pem},
			paths: []string{"root.pem"},
		},
		{
			name:      "go-quicbaas root with no organization, organization configured empty",
			files:     map[string][]byte{"root.pem": noOrgRoot.pem},
			paths:     []string{"root.pem"},
			rootCN:    "Acme Platform Root",
			wantErr:   ErrTCGAnchorIsPlatformRoot,
			wantField: "ca.tcg.trust_anchor_paths[0]",
		},
		{
			name:    "root with no organization accepted under a configured organization",
			files:   map[string][]byte{"root.pem": noOrgRoot.pem},
			paths:   []string{"root.pem"},
			rootCN:  "Acme Platform Root",
			rootOrg: "Acme",
		},
		{
			name: "empty list accepted",
		},
	}

	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			caseDir := filepath.Join(dir, "case", string(rune('a'+i)))
			require.NoError(t, os.MkdirAll(caseDir, 0o700))
			for name, data := range tc.files {
				writeTCGTestFile(t, caseDir, name, data)
			}
			cfg := tcgValidatableConfig(t, Default())
			if tc.rootCN != "" {
				cfg.CA.RootCommonName = tc.rootCN
				cfg.CA.RootOrganization = tc.rootOrg
			}
			for _, p := range tc.paths {
				if p != "" {
					p = filepath.Join(caseDir, p)
				}
				cfg.CA.TCG.TrustAnchorPaths = append(cfg.CA.TCG.TrustAnchorPaths, p)
			}

			err := Validate(cfg)
			if tc.wantErr == nil {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, tc.wantErr)
			var verrs ValidationErrors
			require.True(t, errors.As(err, &verrs))
			require.Len(t, verrs, 1, "only the ca section is refused: %v", err)
			assert.Equal(t, tc.wantField, verrs[0].Field)
		})
	}
}
