// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package service

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	stderrors "errors"
	"strings"
	"sync"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/kvstore"
	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

type planeGuard struct {
	mu sync.Mutex
	kv *kvstore.Store
}

func (g *planeGuard) Create(ctx context.Context, key string, value []byte) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if ok, err := g.kv.Exists(ctx, key); err != nil || ok {
		return false, err
	}
	return true, g.kv.Put(ctx, key, value)
}

func (g *planeGuard) Swap(ctx context.Context, key string, held, next []byte) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.kv.CompareAndSwap(ctx, key, held, next)
}

// Delete removes key only while it still holds held, as cas.Writer does.
func (g *planeGuard) Delete(ctx context.Context, key string, held []byte) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	cur, err := g.kv.Get(ctx, key)
	if errors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !bytes.Equal(cur, held) {
		return false, nil
	}
	return true, g.kv.Delete(ctx, key)
}

type planeLauncher struct{ err error }

func (l *planeLauncher) Launch(context.Context, *serviceplane.Service) error { return l.err }
func (l *planeLauncher) Halt(context.Context, *serviceplane.Service) error   { return nil }

type planeGrant struct{ kind serviceplane.GrantKind }

func (g planeGrant) Kind() serviceplane.GrantKind { return g.kind }
func (g planeGrant) Grant(_ context.Context, m *serviceplane.Manifest, _ string) (string, error) {
	return string(g.kind) + ":" + m.Tenant + "/" + m.Name, nil
}
func (g planeGrant) Revoke(context.Context, *serviceplane.Manifest, string) error { return nil }

type servicesHarness struct {
	svc      ServicesService
	launcher *planeLauncher
	key      ed25519.PrivateKey
	keyring  serviceplane.Keyring
	plane    *serviceplane.Plane
}

func newServicesHarness(t *testing.T) *servicesHarness {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	kv := kvstore.NewMemory()
	store, err := serviceplane.NewStore(&planeGuard{kv: kv}, kv)
	if err != nil {
		t.Fatal(err)
	}
	h := &servicesHarness{launcher: &planeLauncher{}, key: key, keyring: serviceplane.Keyring{"k1": pub}}
	var grants []serviceplane.Grant
	for _, k := range serviceplane.GrantKinds {
		grants = append(grants, planeGrant{kind: k})
	}
	plane, err := serviceplane.NewPlane(serviceplane.Config{
		Store: store, Verifier: serviceplane.Keyring{"k1": pub}, Launcher: h.launcher, Grants: grants,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.plane = plane
	h.svc = NewServicesService(func(context.Context) (*serviceplane.Plane, error) { return plane, nil })
	return h
}

// release signs a service release of tenant/name and wraps it in the
// redeploy request.
func (h *servicesHarness) release(t *testing.T, tenant, name string) *RedeployServiceRequest {
	t.Helper()
	m := *h.signed(t, tenant, name).Manifest
	var rel serviceplane.Release
	rel.Kind = serviceplane.ReleaseService
	rel.Version = "v2"
	rel.PolicyDigest = "sha256:" + strings.Repeat("cd", 32)
	rel.Provenance = "slsa://registry.acme.internal/" + name
	man, err := h.keyring.Verify(&m)
	if err != nil {
		t.Fatal(err)
	}
	rel.Manifest = *man
	sr, err := serviceplane.SignRelease(&rel, "k1", h.key)
	if err != nil {
		t.Fatal(err)
	}
	return &RedeployServiceRequest{Release: sr}
}

// useSlotRoller stands in for the rollout controller: it verifies the
// release and drives FillSlot, SwitchSlot and DrainSlot (A/B) as the
// controller does.
func (h *servicesHarness) useSlotRoller(t *testing.T) {
	h.plane.SetRoller(serviceplane.RollerFunc(func(ctx context.Context, tenant string, sr *serviceplane.SignedRelease) (string, error) {
		rel, err := h.keyring.VerifyRelease(sr)
		if err != nil {
			return "", &serviceplane.ServiceError{Op: "redeploy", Tenant: tenant, Sentinel: serviceplane.ErrSignature, Cause: err}
		}
		if rel.Manifest.Tenant != tenant {
			return "", &serviceplane.ServiceError{Op: "redeploy", Tenant: tenant, Sentinel: serviceplane.ErrSignature,
				Cause: stderrors.New("the release is another tenant's")}
		}
		name := rel.Manifest.Name
		svc, err := h.plane.Get(ctx, tenant, name)
		if err != nil {
			return name, err
		}
		from, to := svc.Slot, "a"
		if from == "a" {
			to = "b"
		}
		epoch := svc.Epoch + 1
		if err := h.plane.FillSlot(ctx, epoch, to, rel); err != nil {
			return name, err
		}
		if err := h.plane.SwitchSlot(ctx, epoch, tenant, name, to); err != nil {
			return name, err
		}
		if from != "" {
			if err := h.plane.DrainSlot(ctx, epoch, tenant, name, from); err != nil {
				return name, err
			}
		}
		return name, nil
	}))
}

func TestServicesService_RedeployRollsTheSignedRelease(t *testing.T) {
	h := newServicesHarness(t)
	ctx := in("acme")
	if _, err := h.svc.Deploy(ctx, h.signed(t, "acme", "web")); err != nil {
		t.Fatal(err)
	}
	type roll struct {
		tenant string
		sr     *serviceplane.SignedRelease
	}
	var rolls []roll
	h.plane.SetRoller(serviceplane.RollerFunc(func(_ context.Context, tenant string, sr *serviceplane.SignedRelease) (string, error) {
		rolls = append(rolls, roll{tenant, sr})
		return "web", nil
	}))
	req := h.release(t, "acme", "web")
	rec, err := h.svc.Redeploy(ctx, req)
	if err != nil || rec.Name != "web" {
		t.Fatalf("redeploy = %+v, %v", rec, err)
	}
	if len(rolls) != 1 || rolls[0].sr != req.Release || rolls[0].tenant != "acme" {
		t.Fatalf("rolls = %+v", rolls)
	}
}

func TestServicesService_RedeployWithoutRollerIsConfig(t *testing.T) {
	h := newServicesHarness(t)
	ctx := in("acme")
	_, err := h.svc.Redeploy(ctx, h.release(t, "acme", "web"))
	if !stderrors.Is(err, serviceplane.ErrConfig) {
		t.Fatalf("no roller: error = %v", err)
	}
	for _, req := range []*RedeployServiceRequest{nil, {}} {
		if _, err := h.svc.Redeploy(ctx, req); !stderrors.Is(err, ErrServicesNilRequest) {
			t.Fatalf("redeploy(%+v) error = %v", req, err)
		}
	}
}

func (h *servicesHarness) signed(t *testing.T, tenant, name string) *DeployServiceRequest {
	t.Helper()
	sm, err := serviceplane.Sign(&serviceplane.Manifest{
		Tenant: tenant,
		Name:   name,
		Containers: []serviceplane.Container{{
			Name: name,
			Image: serviceplane.Image{
				Reference:  "registry.acme.internal/" + name,
				Digest:     "sha256:" + strings.Repeat("ab", 32),
				Provenance: "slsa://registry.acme.internal/" + name,
			},
		}},
		Policy:    serviceplane.PolicyRefs{Sandbox: "default", Mount: "ro-root", Network: "egress-none"},
		Resources: serviceplane.Resources{MilliCPU: 250, MemoryBytes: 64 << 20},
		Role:      "operator",
	}, "k1", h.key)
	if err != nil {
		t.Fatal(err)
	}
	return &DeployServiceRequest{Manifest: sm}
}

func in(tenant string) context.Context {
	return tenantctx.WithTenant(context.Background(), tenant)
}

func wantCode(t *testing.T, err error, code errors.ErrorCode) {
	t.Helper()
	if got := errors.Code(err); got != code {
		t.Fatalf("error %v has code %v, want %v", err, got, code)
	}
}

func TestServicesService_TheSevenVerbsInTheCallersTenant(t *testing.T) {
	h := newServicesHarness(t)
	ctx := in("acme")
	rec, err := h.svc.Deploy(ctx, h.signed(t, "acme", "web"))
	if err != nil {
		t.Fatal(err)
	}
	if rec.State != "running" || rec.KeyID != "k1" || len(rec.Manifest.Containers) != 1 || rec.Manifest.Containers[0].Image.Reference != "registry.acme.internal/web" ||
		rec.Grants["identity"] != "identity:acme/web" || len(rec.Grants) != 5 {
		t.Fatalf("deployed = %+v", rec)
	}
	name := &ServiceNameRequest{Name: "web"}
	for _, step := range []struct {
		verb  func(context.Context, *ServiceNameRequest) (*ServiceRecord, error)
		state string
	}{{h.svc.Stop, "stopped"}, {h.svc.Start, "running"}, {h.svc.Restart, "running"}} {
		if rec, err = step.verb(ctx, name); err != nil || rec.State != step.state {
			t.Fatalf("verb -> %+v, %v, want %s", rec, err, step.state)
		}
	}
	if rec.Restarts != 1 {
		t.Fatalf("restarted = %+v", rec)
	}
	h.useSlotRoller(t)
	if rec, err = h.svc.Redeploy(ctx, h.release(t, "acme", "web")); err != nil || rec.Revision != 2 {
		t.Fatalf("redeploy = %+v, %v", rec, err)
	}
	if err := h.svc.Undeploy(ctx, name); err != nil {
		t.Fatal(err)
	}
	_, err = h.svc.Start(ctx, name)
	wantCode(t, err, errors.ErrNotFound)
}

func TestServicesService_ResumeAfterAFailedLaunch(t *testing.T) {
	h := newServicesHarness(t)
	ctx := in("acme")
	h.launcher.err = stderrors.New("image pull failed")
	_, err := h.svc.Deploy(ctx, h.signed(t, "acme", "web"))
	wantCode(t, err, errors.ErrUnavailable)
	h.launcher.err = nil
	rec, err := h.svc.Resume(ctx, &ServiceNameRequest{Name: "web"})
	if err != nil || rec.State != "running" {
		t.Fatalf("resume = %+v, %v", rec, err)
	}
}

func TestServicesService_RefusesAnotherTenant(t *testing.T) {
	h := newServicesHarness(t)
	if _, err := h.svc.Deploy(in("acme"), h.signed(t, "acme", "web")); err != nil {
		t.Fatal(err)
	}
	_, err := h.svc.Deploy(in("acme"), h.signed(t, "other", "api"))
	wantCode(t, err, errors.ErrForbidden)
	web := &ServiceNameRequest{Name: "web"}
	_, err = h.svc.Stop(in("other"), web)
	wantCode(t, err, errors.ErrNotFound)
	_, err = h.svc.Stop(tenantctx.WithSystem(context.Background()), web)
	wantCode(t, err, errors.ErrForbidden)
	_, err = h.svc.Stop(context.Background(), web)
	if err == nil {
		t.Fatal("a caller with no tenant stopped a service")
	}
}

func TestServicesService_CodesThePlanesRefusals(t *testing.T) {
	h := newServicesHarness(t)
	ctx := in("acme")
	req := h.signed(t, "acme", "web")
	if _, err := h.svc.Deploy(ctx, req); err != nil {
		t.Fatal(err)
	}
	_, err := h.svc.Deploy(ctx, req)
	wantCode(t, err, errors.ErrAlreadyExists)
	_, err = h.svc.Start(ctx, &ServiceNameRequest{Name: "web"})
	wantCode(t, err, errors.ErrPreconditionFailed)
	h.useSlotRoller(t)
	rel := h.release(t, "acme", "web").Release
	tampered := *rel
	tampered.Signature = append([]byte{}, rel.Signature...)
	tampered.Signature[0] ^= 0xff
	_, err = h.svc.Redeploy(ctx, &RedeployServiceRequest{Release: &tampered})
	wantCode(t, err, errors.ErrForbidden)
	_, err = h.svc.Deploy(ctx, &DeployServiceRequest{})
	wantCode(t, err, errors.ErrInvalidInput)
	_, err = h.svc.Stop(ctx, nil)
	wantCode(t, err, errors.ErrInvalidInput)
}

func TestServicesService_NotConfigured(t *testing.T) {
	svc := NewServicesService(nil)
	_, err := svc.Stop(in("acme"), &ServiceNameRequest{Name: "web"})
	wantCode(t, err, errors.ErrPreconditionFailed)
	if !stderrors.Is(err, ErrServicePlaneNotConfigured) {
		t.Fatalf("error = %v", err)
	}
	failing := NewServicesService(func(context.Context) (*serviceplane.Plane, error) {
		return nil, stderrors.New("platform shard down")
	})
	_, err = failing.Stop(in("acme"), &ServiceNameRequest{Name: "web"})
	wantCode(t, err, errors.ErrUnavailable)
}

// TestServicesService_UndeployAndRedeployRefusals: a nil request, a node
// without a service plane, another tenant's service and an unknown name are
// refused before or by the plane, and the service stays deployed.
func TestServicesService_UndeployAndRedeployRefusals(t *testing.T) {
	if err := NewServicesService(nil).Undeploy(in("acme"), nil); !stderrors.Is(err, ErrServicesNilRequest) {
		t.Fatalf("Undeploy(nil) = %v", err)
	}
	if _, err := NewServicesService(nil).Redeploy(in("acme"), &RedeployServiceRequest{}); !stderrors.Is(err, ErrServicesNilRequest) {
		t.Fatalf("Redeploy(no release) = %v", err)
	}
	err := NewServicesService(nil).Undeploy(in("acme"), &ServiceNameRequest{Name: "web"})
	wantCode(t, err, errors.ErrPreconditionFailed)

	h := newServicesHarness(t)
	if _, err := h.svc.Deploy(in("acme"), h.signed(t, "acme", "web")); err != nil {
		t.Fatal(err)
	}
	wantCode(t, h.svc.Undeploy(in("other"), &ServiceNameRequest{Name: "web"}), errors.ErrNotFound)
	wantCode(t, h.svc.Undeploy(in("acme"), &ServiceNameRequest{Name: "missing"}), errors.ErrNotFound)
	if _, err := h.svc.Stop(in("acme"), &ServiceNameRequest{Name: "web"}); err != nil {
		t.Fatalf("the refused undeploys removed the service: %v", err)
	}
}
