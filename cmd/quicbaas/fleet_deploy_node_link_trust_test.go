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

package main

import (
	"bytes"
	"context"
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

	"github.com/jeremyhahn/go-quicbaas/pkg/fleet/deploy"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// nodeLinkTrustDeploy sets up a deploy whose member CAs come from trust and
// whose service records the bundle it was built with. It returns the
// recorded bundles, one per service built.
func nodeLinkTrustDeploy(t *testing.T, trust func(context.Context) ([]byte, error)) *[][]byte {
	t.Helper()
	resetDeployFlags(t)
	deploySSH = "a@b"
	deployServer = "c"
	deployWaitOnline = 0
	fleetOutputFmt = "json"
	setDeployTenant(t, "acme")

	origTrust, origAttempts, origDelay := resolveDeployNodeLinkTrust, deployNodeLinkTrustAttempts, deployNodeLinkTrustRetryDelay
	resolveDeployNodeLinkTrust = trust
	deployNodeLinkTrustAttempts, deployNodeLinkTrustRetryDelay = 3, 0
	t.Cleanup(func() {
		resolveDeployNodeLinkTrust, deployNodeLinkTrustAttempts, deployNodeLinkTrustRetryDelay = origTrust, origAttempts, origDelay
	})

	built := &[][]byte{}
	orig := fleetDeployServiceFactory
	fleetDeployServiceFactory = func(nodeLinkTrust []byte) (service.FleetDeployService, error) {
		*built = append(*built, nodeLinkTrust)
		return &stubDeployService{
			fn: func(context.Context, *deploy.Spec) (*deploy.Result, error) {
				return &deploy.Result{}, nil
			},
			preflight: func(_ context.Context, spec *deploy.Spec) (*deploy.PreflightReport, error) {
				return &deploy.PreflightReport{Host: spec.Host}, nil
			},
		}, nil
	}
	t.Cleanup(func() { fleetDeployServiceFactory = orig })
	return built
}

// A member CA that stays missing fails the deploy with an error naming the
// member, after a bounded number of reads, and no deploy service is built,
// so nothing is issued or written.
func TestFleetDeploy_IncompleteMemberCAsRefused(t *testing.T) {
	reads := 0
	built := nodeLinkTrustDeploy(t, func(context.Context) ([]byte, error) {
		reads++
		return nil, errors.New("node-link trust is incomplete: no published CA for cluster members node-3")
	})

	err := runFleetDeploy(nil, nil)
	if err == nil || !strings.Contains(err.Error(), "node-3") {
		t.Fatalf("runFleetDeploy = %v, want an error naming node-3", err)
	}
	if reads != 3 {
		t.Fatalf("member CAs read %d times, want 3", reads)
	}
	if len(*built) != 0 {
		t.Fatalf("a deploy service was built %d times with an incomplete member set", len(*built))
	}
}

// nonSigningCAPEM is a certificate marked a CA whose key usage allows digital
// signatures only.
func nonSigningCAPEM(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "non-signing CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

// The CLI-only build has no source of the member CAs: its default refuses
// at once, and an empty bundle, or one that is not a set of CA certificates
// alone, is refused the same way. None builds a deploy service, so nothing is
// issued or written.
func TestFleetDeploy_UnavailableMemberCAsRefused(t *testing.T) {
	sources := map[string]func(context.Context) ([]byte, error){
		"the default source": resolveDeployNodeLinkTrust,
		"an empty bundle":    func(context.Context) ([]byte, error) { return []byte(" \n"), nil },
		"a bundle of no CA":  func(context.Context) ([]byte, error) { return []byte("platform CA\nmember 2 CA\n"), nil },
		"a non-CA certificate": func(context.Context) ([]byte, error) {
			return leafPEMForTest(t), nil
		},
		"a CA and text": func(context.Context) ([]byte, error) {
			return append(memberCAsPEM(t, 1), "member 3 CA\n"...), nil
		},
		"text before a CA": func(context.Context) ([]byte, error) {
			return append([]byte("member 1 CA\n"), memberCAsPEM(t, 1)...), nil
		},
		"text between two CAs": func(context.Context) ([]byte, error) {
			return bytes.Join([][]byte{memberCAsPEM(t, 1), memberCAsPEM(t, 1)}, []byte("member 2 CA\n")), nil
		},
		"a damaged block between two CAs": func(context.Context) ([]byte, error) {
			damaged := []byte("-----BEGIN CERTIFICATE-----\n!!!!\n-----END CERTIFICATE-----\n")
			return bytes.Join([][]byte{memberCAsPEM(t, 1), memberCAsPEM(t, 1)}, damaged), nil
		},
		"a CA and a non-CA certificate": func(context.Context) ([]byte, error) {
			return append(memberCAsPEM(t, 1), leafPEMForTest(t)...), nil
		},
		"a CA that may not sign certificates": func(context.Context) ([]byte, error) {
			return nonSigningCAPEM(t), nil
		},
	}
	for name, source := range sources {
		t.Run(name, func(t *testing.T) {
			reads := 0
			built := nodeLinkTrustDeploy(t, func(ctx context.Context) ([]byte, error) {
				reads++
				return source(ctx)
			})

			err := runFleetDeploy(nil, nil)
			var unavailable *deployNodeLinkTrustUnavailableError
			if !errors.As(err, &unavailable) {
				t.Fatalf("runFleetDeploy = %v, want the unavailable-source refusal", err)
			}
			if reads != 1 {
				t.Fatalf("member CAs read %d times, want 1", reads)
			}
			if len(*built) != 0 {
				t.Fatalf("a deploy service was built %d times without the member set", len(*built))
			}
		})
	}
}

// With every member CA present the deploy is built with the full bundle; a
// set that completes on a later read is used.
func TestFleetDeploy_CompleteMemberCAsWritten(t *testing.T) {
	full := memberCAsPEM(t, 3)
	reads := 0
	built := nodeLinkTrustDeploy(t, func(context.Context) ([]byte, error) {
		reads++
		if reads == 1 {
			return nil, errors.New("node-link trust is incomplete: no published CA for cluster members node-3")
		}
		return full, nil
	})

	if err := runFleetDeploy(nil, nil); err != nil {
		t.Fatalf("runFleetDeploy: %v", err)
	}
	if len(*built) != 1 || !bytes.Equal((*built)[0], full) {
		t.Fatalf("deploy built with %q, want the full bundle %q", *built, full)
	}
}

// --preflight reads the member CAs as the deploy does: a set that stays
// incomplete fails the preflight with the deploy's own refusal, before any
// service is built, and a complete set reaches the service it probes with.
func TestFleetDeploy_PreflightReadsTheMemberCAs(t *testing.T) {
	t.Run("incomplete", func(t *testing.T) {
		built := nodeLinkTrustDeploy(t, func(context.Context) ([]byte, error) {
			return nil, errors.New("node-link trust is incomplete: no published CA for cluster members node-3")
		})
		deployPreflightOnly = true
		t.Cleanup(func() { deployPreflightOnly = false })

		if err := runFleetDeploy(nil, nil); err == nil || !strings.Contains(err.Error(), "node-3") {
			t.Fatalf("runFleetDeploy --preflight = %v, want an error naming node-3", err)
		}
		if len(*built) != 0 {
			t.Fatalf("a preflight service was built %d times with an incomplete member set", len(*built))
		}
	})
	t.Run("complete", func(t *testing.T) {
		full := memberCAsPEM(t, 2)
		built := nodeLinkTrustDeploy(t, func(context.Context) ([]byte, error) { return full, nil })
		deployPreflightOnly = true
		t.Cleanup(func() { deployPreflightOnly = false })

		if err := runFleetDeploy(nil, nil); err != nil {
			t.Fatalf("runFleetDeploy --preflight: %v", err)
		}
		if len(*built) != 1 || !bytes.Equal((*built)[0], full) {
			t.Fatalf("preflight built with %q, want the full bundle", *built)
		}
	})
}
