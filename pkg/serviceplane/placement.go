package serviceplane

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/jeremyhahn/go-quicbaas/pkg/scheduler/placement"
)

// Placer chooses the node a service instance runs on: the placement engine
// (pkg/scheduler/placement), which *placement.Placer implements. The plane
// hands it the manifest's PlacementRequest for the instance under the
// service's own tenant, so an instance is placed only among the nodes
// registered in that tenant's placement namespace.
type Placer interface {
	Place(ctx context.Context, tenant string, req *placement.PlacementRequest) (*placement.PlaceResult, error)
	Release(ctx context.Context, tenant, workloadID string) error
}

// InstanceID names the service's instance of the given ordinal,
// <name>.<namespace>-<ordinal>: the placement engine's workload ID for it.
func (m *Manifest) InstanceID(ordinal int) string {
	return m.FullName() + "-" + strconv.Itoa(ordinal)
}

// place asks the plane's placer for the node of the service's instance
// before its first launch, holding the deploy's claim while it does, and
// records the node and the placed workload on the record. A plane without a
// placer leaves both empty: the launcher then records its own node. A
// placement the engine refuses, or one that names no node, refuses the
// deploy: the record is removed and nothing has been granted.
func (p *Plane) place(ctx context.Context, cur *stored, svc *Service, m *Manifest) (*stored, error) {
	if p.placer == nil {
		return cur, nil
	}
	req, err := m.PlacementRequest(m.InstanceID(0))
	var node string
	if err == nil {
		err = p.held(ctx, string(VerbDeploy), &cur, func(c context.Context) error {
			var perr error
			node, perr = p.placeInstance(c, m.Tenant, req)
			return perr
		})
	}
	if lostClaim(err) {
		return nil, err
	}
	if err != nil {
		return nil, p.abandonDeploy(ctx, cur, svc, ErrPlacement, err, "")
	}
	next := *cur.svc
	next.Node, next.Placement, next.UpdatedAt = node, req.WorkloadID, p.now()
	sctx, cancel := settleCtx(ctx)
	st, err := p.store.swap(sctx, string(VerbDeploy), cur, &next)
	cancel()
	if err != nil {
		// The record does not name the placement, so no undeploy would
		// release it: release it here.
		return nil, p.abandonDeploy(ctx, cur, svc, ErrStore, err, req.WorkloadID)
	}
	svc.Node, svc.Placement = node, req.WorkloadID
	return st, nil
}

// placeInstance places one instance and answers its node. A placement an
// earlier deployment of the name left on a node that died or drains
// (PlacementConflictError) is released and the instance placed afresh:
// Deploy created the record anew, so nothing of this deployment runs
// under it.
func (p *Plane) placeInstance(ctx context.Context, tenant string, req *placement.PlacementRequest) (string, error) {
	res, err := p.placer.Place(ctx, tenant, req)
	var conflict *placement.PlacementConflictError
	if errors.As(err, &conflict) {
		if rerr := p.placer.Release(ctx, tenant, req.WorkloadID); rerr != nil && !notPlaced(rerr) {
			return "", fmt.Errorf("release the stale placement of %s: %w", req.WorkloadID, rerr)
		}
		res, err = p.placer.Place(ctx, tenant, req)
	}
	if err != nil {
		return "", fmt.Errorf("place %s: %w", req.WorkloadID, err)
	}
	if res == nil || res.Placement == nil || res.Placement.NodeID == "" {
		return "", fmt.Errorf("place %s: the placer named no node", req.WorkloadID)
	}
	return res.Placement.NodeID, nil
}

// unplace releases the placement the record names, so its resources return
// to the node. A record with none (a plane without a placer, or a service
// deployed before one) and a placement already gone are released.
func (p *Plane) unplace(ctx context.Context, svc *Service) error {
	if svc.Placement == "" {
		return nil
	}
	if p.placer == nil {
		return fmt.Errorf("%w: the record holds placement %s and the plane has no placer to release it", ErrConfig, svc.Placement)
	}
	if err := p.placer.Release(ctx, svc.Tenant, svc.Placement); err != nil && !notPlaced(err) {
		return fmt.Errorf("release the placement of %s: %w", svc.Placement, err)
	}
	return nil
}

// abandonDeploy removes the record of a deploy that granted nothing and
// returns the deploy's error. A non-empty placed workload is released first.
func (p *Plane) abandonDeploy(ctx context.Context, cur *stored, svc *Service, sentinel, cause error, placed string) error {
	sctx, cancel := settleCtx(ctx)
	defer cancel()
	if placed != "" && p.placer != nil {
		if err := p.placer.Release(sctx, svc.Tenant, placed); err != nil && !notPlaced(err) {
			cause = errors.Join(cause, fmt.Errorf("release the placement of %s: %w", placed, err))
		}
	}
	if err := p.store.remove(sctx, string(VerbDeploy), cur); err != nil {
		cause = errors.Join(cause, err)
	}
	return p.fail(string(VerbDeploy), svc, sentinel, cause)
}

// notPlaced reports a release of a workload the engine holds no placement
// for.
func notPlaced(err error) bool {
	var nf *placement.PlacementNotFoundError
	return errors.As(err, &nf)
}
