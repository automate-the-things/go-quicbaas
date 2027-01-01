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

package rollout

import (
	"context"
	"errors"

	"github.com/jeremyhahn/go-quicbaas/pkg/serviceplane"
)

var (
	_ SlotRuntime               = PlaneSlots{}
	_ Admission                 = PlaneSlots{}
	_ NameSwitch                = PlaneNames{}
	_ serviceplane.Roller       = PlaneRoller{}
	_ serviceplane.OwnedDeleter = PlaneRoller{}

	_ serviceplane.InstanceReplacer = PlaneRoller{}
)

// PlaneSlots is the SlotRuntime over a plane's own slot verbs: Fill is
// Plane.FillSlot and Drain is Plane.DrainSlot, which start and stop slot
// instances through the plane's launcher. The plane fences each call
// durably with the claim's epoch, so an older one is refused with ErrFenced
// (the plane's error, answered unchanged).
type PlaneSlots struct {
	Plane *serviceplane.Plane
}

// Fill starts r in slot under f's epoch.
func (s PlaneSlots) Fill(ctx context.Context, f Fence, slot Slot, r *serviceplane.Release) error {
	return s.Plane.FillSlot(serviceplane.WithGeneration(ctx, f.Generation), f.Epoch, string(slot), r)
}

// AdmitRelease runs the plane's admission on a verified release of tenant.
func (s PlaneSlots) AdmitRelease(tenant string, r *serviceplane.Release) error {
	return s.Plane.AdmitRelease(tenant, r)
}

// Generation answers the deployment generation of the service the plane
// holds under the name; deployed is false when it holds none.
func (s PlaneSlots) Generation(ctx context.Context, tenant, service string) (string, bool, error) {
	svc, err := s.Plane.Get(ctx, tenant, service)
	if errors.Is(err, serviceplane.ErrNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return svc.Generation, true, nil
}

// Drain stops what slot runs under f's epoch.
func (s PlaneSlots) Drain(ctx context.Context, f Fence, slot Slot) error {
	return s.Plane.DrainSlot(serviceplane.WithGeneration(ctx, f.Generation), f.Epoch, f.Tenant, f.Service, string(slot))
}

// PlaneNames is the NameSwitch over Plane.SwitchSlot: the switch applies
// the service's grants for the slot's manifest, which moves its registered
// name, under the claim's epoch.
type PlaneNames struct {
	Plane *serviceplane.Plane
}

// Switch makes slot the service's active instance under f's epoch.
func (n PlaneNames) Switch(ctx context.Context, f Fence, slot Slot) error {
	return n.Plane.SwitchSlot(serviceplane.WithGeneration(ctx, f.Generation), f.Epoch, f.Tenant, f.Service, string(slot))
}

// PlaneRoller is the plane's Roller: it rolls a signed release out through
// the Controller, which verifies it against its keyring before any slot is
// filled.
type PlaneRoller struct {
	Controller *Controller
}

// Roll rolls sr out for tenant and answers the service it is for; on an
// error the service is answered when it is known.
func (p PlaneRoller) Roll(ctx context.Context, tenant string, sr *serviceplane.SignedRelease) (string, error) {
	slots, err := p.Controller.Roll(ctx, tenant, sr)
	var name string
	if slots != nil {
		name = slots.Service
	}
	return name, err
}

// DeleteOwned deletes the slot record the tenant's service owns through the
// controller; Plane.Undeploy calls it before it removes the service.
func (p PlaneRoller) DeleteOwned(ctx context.Context, tenant, service string) error {
	return p.Controller.DeleteOwned(ctx, tenant, service)
}

// ReplaceInstance replaces a failed instance of the tenant's service through
// the controller; the plane calls it for an instance whose sandbox is lost.
func (p PlaneRoller) ReplaceInstance(ctx context.Context, tenant, service string, relaunch func(context.Context) error) error {
	return p.Controller.ReplaceInstance(ctx, tenant, service, relaunch)
}

// ResumeAll resumes every rollout in flight through the controller; the
// node's recovery calls it so the leader takes over rollouts in flight.
func (p PlaneRoller) ResumeAll(ctx context.Context) ([]*Slots, error) {
	return p.Controller.ResumeAll(ctx)
}

// NewPlaneStrategy answers the ABSwitch that rolls releases through plane's
// slot verbs and appraises each filled slot with appraiser.
func NewPlaneStrategy(plane *serviceplane.Plane, appraiser Appraiser) ABSwitch {
	return ABSwitch{Slots: PlaneSlots{Plane: plane}, Appraiser: appraiser, Names: PlaneNames{Plane: plane}, Services: PlaneSlots{Plane: plane}}
}
