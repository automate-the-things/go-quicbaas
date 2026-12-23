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

package service

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"
)

// memberCertPEM returns a self-signed certificate with the given CA mark and
// key usage as one PEM block with headers.
func memberCertPEM(t *testing.T, isCA bool, usage x509.KeyUsage, headers map[string]string) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "member"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              usage,
		BasicConstraintsValid: true,
		IsCA:                  isCA,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Headers: headers, Bytes: der})
}

// A member-CA bundle holds CA certificates that may sign and nothing else;
// anything more refuses the whole bundle with an error that names the cause.
func TestCheckMemberCABundle(t *testing.T) {
	ca := memberCertPEM(t, true, x509.KeyUsageCertSign, nil)
	second := memberCertPEM(t, true, x509.KeyUsageCertSign, nil)
	damaged := []byte("-----BEGIN CERTIFICATE-----\n!!!!\n-----END CERTIFICATE-----\n")
	text := []byte("member 3 CA\n")
	blank := []byte("\n \n")
	join := func(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

	cases := []struct {
		name   string
		bundle []byte
		want   string // the word that names the cause; empty when accepted
	}{
		{"one CA", ca, ""},
		{"a CA without key usage", memberCertPEM(t, true, 0, nil), ""},
		{"two CAs among blank lines", join(blank, ca, blank, second, blank), ""},
		{"nil", nil, "no CA certificate"},
		{"white space only", []byte(" \n\t\n"), "no CA certificate"},
		{"plain text", text, "text outside"},
		{"text before the first CA", join(text, ca), "text outside its certificates, before block 1"},
		{"text between two CAs", join(ca, text, second), "text outside its certificates, before block 2"},
		{"text after the last CA", join(ca, second, text), "text outside its certificates, before block 3"},
		{"a damaged block between two CAs", join(ca, damaged, second), "block 2 is not a readable PEM block"},
		{"a damaged last block", join(ca, damaged), "block 2 is not a readable PEM block"},
		{"a private key after a CA", join(ca, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte{1, 2, 3}})), "PRIVATE KEY"},
		{"a certificate with a PEM header", memberCertPEM(t, true, x509.KeyUsageCertSign, map[string]string{"Member": "3"}), "PEM headers"},
		{"a certificate that does not parse", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte{1, 2, 3}}), "does not parse"},
		{"a leaf after a CA", join(ca, memberCertPEM(t, false, x509.KeyUsageDigitalSignature, nil)), "is a CA certificate: certificate 2"},
		{"a CA that may not sign certificates", memberCertPEM(t, true, x509.KeyUsageDigitalSignature, nil), "key usage"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckMemberCABundle(tc.bundle)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("CheckMemberCABundle = %v, want the bundle accepted", err)
				}
				return
			}
			var invalid *MemberCABundleError
			if !errors.As(err, &invalid) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("CheckMemberCABundle = %v, want a *MemberCABundleError containing %q", err, tc.want)
			}
		})
	}
}
