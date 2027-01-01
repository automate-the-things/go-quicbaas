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

package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
)

const (
	testRole    = "role-12"
	testLeaseID = "lease-34"
	testSecret  = "generated-secret-value"
)

var (
	errRefused = errors.New("refused by the server")
	expiry     = time.Date(2031, 2, 3, 4, 5, 6, 0, time.UTC)
	renewed    = time.Date(2032, 3, 4, 5, 6, 7, 0, time.UTC)
)

// fakeSecrets answers the calls the example makes and fails the one named by
// failing. It records the calls in order and what they asked for.
type fakeSecrets struct {
	quicbaas.DynamicSecretsClient
	failing string
	noLease bool
	calls   []string
	role    *quicbaas.DynamicSecretsCreateRoleRequest
	names   []string
	leases  []string
}

func (f *fakeSecrets) call(name string) error {
	f.calls = append(f.calls, name)
	if f.failing == name {
		return errRefused
	}
	return nil
}

func (f *fakeSecrets) CreateRole(_ context.Context, req *quicbaas.DynamicSecretsCreateRoleRequest) (*quicbaas.DynamicSecretsCreateRoleResponse, error) {
	f.role = req
	if err := f.call("CreateRole"); err != nil {
		return nil, err
	}
	return &quicbaas.DynamicSecretsCreateRoleResponse{}, nil
}

func (f *fakeSecrets) GenerateCredential(_ context.Context, req *quicbaas.GenerateCredentialRequest) (*quicbaas.GenerateCredentialResponse, error) {
	f.names = append(f.names, req.RoleName)
	if err := f.call("GenerateCredential"); err != nil {
		return nil, err
	}
	resp := &quicbaas.GenerateCredentialResponse{
		Credential: &quicbaas.DynamicSecretsCredential{CredentialID: "credential-56", Data: map[string]string{"value": testSecret}},
		LeaseID:    testLeaseID,
	}
	if !f.noLease {
		resp.Lease = &quicbaas.DynamicSecretsLease{LeaseID: testLeaseID, TTL: 7 * time.Minute, ExpiresAt: expiry}
	}
	return resp, nil
}

func (f *fakeSecrets) RenewLease(_ context.Context, req *quicbaas.RenewLeaseRequest) (*quicbaas.RenewLeaseResponse, error) {
	f.leases = append(f.leases, req.LeaseID)
	if err := f.call("RenewLease"); err != nil {
		return nil, err
	}
	return &quicbaas.RenewLeaseResponse{Lease: &quicbaas.DynamicSecretsLease{LeaseID: testLeaseID, TTL: 9 * time.Minute, ExpiresAt: renewed}}, nil
}

func (f *fakeSecrets) ListLeases(context.Context, *quicbaas.ListLeasesRequest) (*quicbaas.ListLeasesResponse, error) {
	if err := f.call("ListLeases"); err != nil {
		return nil, err
	}
	return &quicbaas.ListLeasesResponse{Leases: []*quicbaas.DynamicSecretsLease{{LeaseID: "lease-78"}}, Count: 1}, nil
}

func (f *fakeSecrets) RevokeLease(_ context.Context, req *quicbaas.RevokeLeaseRequest) (*quicbaas.RevokeLeaseResponse, error) {
	f.leases = append(f.leases, req.LeaseID)
	if err := f.call("RevokeLease"); err != nil {
		return nil, err
	}
	return &quicbaas.RevokeLeaseResponse{}, nil
}

func (f *fakeSecrets) DeleteRole(_ context.Context, req *quicbaas.DynamicSecretsDeleteRoleRequest) (*quicbaas.DynamicSecretsDeleteRoleResponse, error) {
	f.names = append(f.names, req.Name)
	if err := f.call("DeleteRole"); err != nil {
		return nil, err
	}
	return &quicbaas.DynamicSecretsDeleteRoleResponse{}, nil
}

// steps lists the calls in order, each with a text only its result prints and
// whether a role and a lease are on the server when it fails.
var steps = []struct {
	call      string
	result    string
	roleLeft  bool
	leaseLeft bool
}{
	{"CreateRole", "Role created", false, false},
	{"GenerateCredential", "credential-56", true, false},
	{"RenewLease", renewed.Format(time.RFC3339), true, true},
	{"ListLeases", "lease-78", true, true},
	{"RevokeLease", "Lease revoked", true, true},
	{"DeleteRole", "Role deleted", true, false},
}

func TestRun_PrintsWhatTheServerAnswered(t *testing.T) {
	fake := &fakeSecrets{}
	var out bytes.Buffer
	if err := run(context.Background(), fake, testRole, &out); err != nil {
		t.Fatalf("run: %v", err)
	}
	wants := []string{testLeaseID, "7m0s", expiry.Format(time.RFC3339), "9m0s", "not printed"}
	for _, s := range steps {
		wants = append(wants, s.result)
	}
	for _, want := range wants {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q", want)
		}
	}
	if strings.Contains(out.String(), testSecret) {
		t.Error("output holds the credential data")
	}

	if fake.role.Name != testRole || fake.role.GeneratorType != "credential" ||
		fake.role.DefaultTTL != 5*time.Minute || fake.role.MaxTTL != time.Hour {
		t.Errorf("created role %+v", fake.role)
	}
	for _, name := range fake.names {
		if name != testRole {
			t.Errorf("used role %q, want %q", name, testRole)
		}
	}
	for _, id := range fake.leases {
		if id != testLeaseID {
			t.Errorf("used lease %q, want %q", id, testLeaseID)
		}
	}
}

func TestRun_StopsAtTheFailedCall(t *testing.T) {
	for i, s := range steps {
		t.Run(s.call, func(t *testing.T) {
			fake := &fakeSecrets{failing: s.call}
			var out bytes.Buffer
			err := run(context.Background(), fake, testRole, &out)
			if !errors.Is(err, errRefused) {
				t.Fatalf("run = %v, want the error of %s", err, s.call)
			}
			if err.Error() == errRefused.Error() {
				t.Errorf("error %q does not say which step failed", err)
			}
			if got := strings.Contains(err.Error(), testRole); got != s.roleLeft {
				t.Errorf("error %q names the role: %v, want %v", err, got, s.roleLeft)
			}
			if got := strings.Contains(err.Error(), testLeaseID); got != s.leaseLeft {
				t.Errorf("error %q names the lease: %v, want %v", err, got, s.leaseLeft)
			}
			if len(fake.calls) != i+1 {
				t.Errorf("calls = %v, want none after %s", fake.calls, s.call)
			}
			for _, later := range steps[i:] {
				if strings.Contains(out.String(), later.result) {
					t.Errorf("output holds %q though %s did not succeed", later.result, later.call)
				}
			}
		})
	}
}

func TestRun_AnswerWithoutLease(t *testing.T) {
	var out bytes.Buffer
	err := run(context.Background(), &fakeSecrets{noLease: true}, testRole, &out)
	if err == nil {
		t.Fatal("expected an error for an answer without a lease")
	}
	for _, want := range []string{testRole, testLeaseID} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %q", err, want)
		}
	}
}
