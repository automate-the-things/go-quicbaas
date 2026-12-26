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

// Fleet node declarations (SPEC row fleet-node-enrolment, slice
// fleet-node-object, go-quicbaas#3550). A declaration is the tenant-scoped
// object that says a node may exist: its id is never reused, and its names
// are reserved when it is created. It holds no credential and issues no
// certificate; joining is go-xkms's ACME.

package service

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

const (
	// fleetNodeRegisterKeyspace holds one register per tenant. A tenant's
	// declarations share one key so that a create reserves all of its names
	// in one compare-and-swap, on every isolation tier.
	fleetNodeRegisterKeyspace = "orch/fleet-node-declarations/"

	// MaxFleetNodeDeclarations bounds a tenant's register.
	MaxFleetNodeDeclarations = 2048

	// MaxFleetNodeDNSNames bounds the extra names of one declaration.
	MaxFleetNodeDNSNames = 16

	maxDNSNameLength            = 253
	fleetNodeRegisterCASRetries = 16
)

var fleetNodeLabelPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

var (
	// ErrFleetNodeDeclarationsUnbound is returned by every verb before the
	// server binds the service to its KV.
	ErrFleetNodeDeclarationsUnbound = stderrors.New("fleet node declarations: not bound to a store")
	// ErrFleetNodeDeclarationsUnguarded is returned when the KV cannot decide
	// a guarded create and swap.
	ErrFleetNodeDeclarationsUnguarded = stderrors.New("fleet node declarations: the store cannot guard a create and swap")
	// ErrFleetNodeNameReserved is returned when another declaration of the
	// tenant holds one of the names.
	ErrFleetNodeNameReserved = stderrors.New("fleet node declarations: the name is reserved by another declaration")
	// ErrFleetNodeDeclarationNotFound is returned for an id or name the
	// caller's tenant does not declare.
	ErrFleetNodeDeclarationNotFound = stderrors.New("fleet node declarations: no such declaration")
	// ErrFleetNodeRegisterFull is returned at MaxFleetNodeDeclarations.
	ErrFleetNodeRegisterFull = stderrors.New("fleet node declarations: the tenant's register is full")
	// ErrFleetNodeRegisterBusy is returned when concurrent writers kept
	// changing the register.
	ErrFleetNodeRegisterBusy = stderrors.New("fleet node declarations: the register kept changing; try again")
)

// FleetNodeDeclaration is a declared fleet node. Every settable field is
// replace-only: a change is a delete and a new declaration with a new id.
type FleetNodeDeclaration struct {
	// ID is assigned at create and never reused, also when the same name is
	// declared again.
	ID       string `json:"id"`
	TenantID string `json:"tenant_id"`
	// Name is the node's name (a lower-case DNS label).
	Name string `json:"name"`
	// DNSNames are extra DNS names of the node, reserved with Name.
	DNSNames  []string  `json:"dns_names,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

func (d *FleetNodeDeclaration) names() []string {
	return append([]string{d.Name}, d.DNSNames...)
}

// DeclareFleetNodeRequest declares one fleet node.
type DeclareFleetNodeRequest struct {
	Name     string   `json:"name"`
	DNSNames []string `json:"dns_names,omitempty"`
}

type fleetNodeRegister struct {
	Declarations []FleetNodeDeclaration `json:"declarations"`
}

// FleetNodeDeclarationService keeps a tenant's fleet node declarations. The
// tenant is the caller's; naming another is refused.
type FleetNodeDeclarationService interface {
	DeclareFleetNode(ctx context.Context, tenantID string, req *DeclareFleetNodeRequest) (*FleetNodeDeclaration, error)
	GetFleetNodeDeclaration(ctx context.Context, tenantID, id string) (*FleetNodeDeclaration, error)
	GetFleetNodeDeclarationByName(ctx context.Context, tenantID, name string) (*FleetNodeDeclaration, error)
	// ListFleetNodeDeclarations returns the declarations sorted by name.
	ListFleetNodeDeclarations(ctx context.Context, tenantID string) ([]FleetNodeDeclaration, error)
	// DeleteFleetNodeDeclaration removes the declaration and releases its
	// names; its id stays retired.
	DeleteFleetNodeDeclaration(ctx context.Context, tenantID, id string) error
}

// FleetNodeDeclarationProvider is implemented by a facade that serves fleet
// node declarations.
type FleetNodeDeclarationProvider interface {
	FleetNodeDeclarations() FleetNodeDeclarationService
}

// FleetNodeDeclarationBinder binds the service to the tenant-routed KV once
// the server has built it.
type FleetNodeDeclarationBinder interface {
	BindFleetNodeDeclarations(kv interfaces.KVStore) error
}

type fleetNodeRegisterKV interface {
	interfaces.KVStore
	PutIfAbsent(ctx context.Context, key string, value []byte) (bool, error)
	CompareAndSwap(ctx context.Context, key string, expected, next []byte) (bool, error)
}

type fleetNodeDeclarationService struct {
	mu sync.RWMutex
	kv fleetNodeRegisterKV
}

// NewFleetNodeDeclarationService returns an unbound service: every verb fails
// with ErrUnavailable until BindFleetNodeDeclarations.
func NewFleetNodeDeclarationService() FleetNodeDeclarationService {
	return &fleetNodeDeclarationService{}
}

// BindFleetNodeDeclarations implements FleetNodeDeclarationBinder.
func (s *fleetNodeDeclarationService) BindFleetNodeDeclarations(kv interfaces.KVStore) error {
	guarded, ok := kv.(fleetNodeRegisterKV)
	if !ok {
		return ErrFleetNodeDeclarationsUnguarded
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.kv = guarded
	return nil
}

func fleetNodeDeclarationError(code errors.ErrorCode, op string, err error) error {
	return &errors.QBError{Code: code, Op: "FleetNodeDeclarationService." + op, Err: err}
}

// begin resolves the caller's tenant, binds it to the context the
// tenant-routed KV reads and returns the tenant's register key.
func (s *fleetNodeDeclarationService) begin(ctx context.Context, op, requested string) (context.Context, string, fleetNodeRegisterKV, error) {
	tenantID, err := tenantctx.Target(ctx, "fleet_node_declaration."+op, requested)
	if err != nil {
		return ctx, "", nil, err
	}
	if tenantID == "" || strings.Contains(tenantID, "/") {
		return ctx, "", nil, fleetNodeDeclarationError(errors.ErrInvalidInput, op, fmt.Errorf("tenant %q is not a valid key segment", tenantID))
	}
	s.mu.RLock()
	kv := s.kv
	s.mu.RUnlock()
	if kv == nil {
		return ctx, "", nil, fleetNodeDeclarationError(errors.ErrUnavailable, op, ErrFleetNodeDeclarationsUnbound)
	}
	if orchestration.TenantFromContext(ctx) == "" {
		ctx = orchestration.ContextWithTenant(ctx, tenantID)
	}
	return ctx, tenantID, kv, nil
}

// readFleetNodeRegister returns the register and its stored bytes, which are
// nil when the tenant has none yet.
func readFleetNodeRegister(ctx context.Context, kv fleetNodeRegisterKV, op, tenantID string) ([]byte, *fleetNodeRegister, error) {
	raw, err := kv.Get(ctx, fleetNodeRegisterKeyspace+tenantID)
	if err != nil && !errors.IsNotFound(err) {
		return nil, nil, fleetNodeDeclarationError(errors.ErrInternal, op, fmt.Errorf("read the register of tenant %q: %w", tenantID, err))
	}
	register := &fleetNodeRegister{}
	if err != nil || raw == nil {
		return nil, register, nil
	}
	if err := json.Unmarshal(raw, register); err != nil {
		return nil, nil, fleetNodeDeclarationError(errors.ErrInternal, op, fmt.Errorf("decode the register of tenant %q: %w", tenantID, err))
	}
	return raw, register, nil
}

// updateFleetNodeRegister applies change to the current register and stores
// the result only if the register did not change meanwhile; otherwise change
// runs again on the new register.
func updateFleetNodeRegister(ctx context.Context, kv fleetNodeRegisterKV, op, tenantID string, change func(*fleetNodeRegister) error) error {
	key := fleetNodeRegisterKeyspace + tenantID
	for range fleetNodeRegisterCASRetries {
		raw, register, err := readFleetNodeRegister(ctx, kv, op, tenantID)
		if err != nil {
			return err
		}
		if err := change(register); err != nil {
			return err
		}
		next, err := json.Marshal(register)
		if err != nil {
			return fleetNodeDeclarationError(errors.ErrInternal, op, fmt.Errorf("encode the register of tenant %q: %w", tenantID, err))
		}
		var stored bool
		if raw == nil {
			stored, err = kv.PutIfAbsent(ctx, key, next)
		} else {
			stored, err = kv.CompareAndSwap(ctx, key, raw, next)
		}
		if err != nil {
			return fleetNodeDeclarationError(errors.ErrInternal, op, fmt.Errorf("store the register of tenant %q: %w", tenantID, err))
		}
		if stored {
			return nil
		}
	}
	return fleetNodeDeclarationError(errors.ErrConflict, op, ErrFleetNodeRegisterBusy)
}

func validateFleetNodeNames(req *DeclareFleetNodeRequest) error {
	if req == nil {
		return stderrors.New("a declaration is required")
	}
	if !fleetNodeLabelPattern.MatchString(req.Name) {
		return fmt.Errorf("node name %q is not a lower-case DNS label", req.Name)
	}
	if len(req.DNSNames) > MaxFleetNodeDNSNames {
		return fmt.Errorf("%d dns names exceed the limit of %d", len(req.DNSNames), MaxFleetNodeDNSNames)
	}
	seen := map[string]bool{req.Name: true}
	for _, name := range req.DNSNames {
		if len(name) > maxDNSNameLength {
			return fmt.Errorf("a dns name of %d characters exceeds the limit of %d", len(name), maxDNSNameLength)
		}
		for label := range strings.SplitSeq(name, ".") {
			if !fleetNodeLabelPattern.MatchString(label) {
				return fmt.Errorf("dns name %q is not a lower-case DNS name", name)
			}
		}
		if seen[name] {
			return fmt.Errorf("name %q is given twice", name)
		}
		seen[name] = true
	}
	return nil
}

// DeclareFleetNode implements FleetNodeDeclarationService.
func (s *fleetNodeDeclarationService) DeclareFleetNode(ctx context.Context, tenantID string, req *DeclareFleetNodeRequest) (*FleetNodeDeclaration, error) {
	const op = "DeclareFleetNode"
	ctx, tenantID, kv, err := s.begin(ctx, op, tenantID)
	if err != nil {
		return nil, err
	}
	if err := validateFleetNodeNames(req); err != nil {
		return nil, fleetNodeDeclarationError(errors.ErrInvalidInput, op, err)
	}
	id, err := uuid.NewRandom()
	if err != nil {
		return nil, fleetNodeDeclarationError(errors.ErrInternal, op, fmt.Errorf("generate the id of node %q: %w", req.Name, err))
	}
	declaration := FleetNodeDeclaration{
		ID:        id.String(),
		TenantID:  tenantID,
		Name:      req.Name,
		DNSNames:  slices.Clone(req.DNSNames),
		CreatedAt: time.Now().UTC(),
	}
	err = updateFleetNodeRegister(ctx, kv, op, tenantID, func(register *fleetNodeRegister) error {
		if len(register.Declarations) >= MaxFleetNodeDeclarations {
			return fleetNodeDeclarationError(errors.ErrConflict, op, ErrFleetNodeRegisterFull)
		}
		for i := range register.Declarations {
			for _, held := range register.Declarations[i].names() {
				if slices.Contains(declaration.names(), held) {
					return fleetNodeDeclarationError(errors.ErrAlreadyExists, op, fmt.Errorf("%w: %q", ErrFleetNodeNameReserved, held))
				}
			}
		}
		register.Declarations = append(register.Declarations, declaration)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &declaration, nil
}

func (s *fleetNodeDeclarationService) find(ctx context.Context, op, tenantID, wanted string, match func(*FleetNodeDeclaration) bool) (*FleetNodeDeclaration, error) {
	ctx, tenantID, kv, err := s.begin(ctx, op, tenantID)
	if err != nil {
		return nil, err
	}
	_, register, err := readFleetNodeRegister(ctx, kv, op, tenantID)
	if err != nil {
		return nil, err
	}
	for i := range register.Declarations {
		if match(&register.Declarations[i]) {
			return &register.Declarations[i], nil
		}
	}
	return nil, fleetNodeDeclarationError(errors.ErrNotFound, op, fmt.Errorf("%w: %q", ErrFleetNodeDeclarationNotFound, wanted))
}

// GetFleetNodeDeclaration implements FleetNodeDeclarationService.
func (s *fleetNodeDeclarationService) GetFleetNodeDeclaration(ctx context.Context, tenantID, id string) (*FleetNodeDeclaration, error) {
	return s.find(ctx, "GetFleetNodeDeclaration", tenantID, id, func(d *FleetNodeDeclaration) bool { return d.ID == id })
}

// GetFleetNodeDeclarationByName implements FleetNodeDeclarationService.
func (s *fleetNodeDeclarationService) GetFleetNodeDeclarationByName(ctx context.Context, tenantID, name string) (*FleetNodeDeclaration, error) {
	return s.find(ctx, "GetFleetNodeDeclarationByName", tenantID, name, func(d *FleetNodeDeclaration) bool { return d.Name == name })
}

// ListFleetNodeDeclarations implements FleetNodeDeclarationService.
func (s *fleetNodeDeclarationService) ListFleetNodeDeclarations(ctx context.Context, tenantID string) ([]FleetNodeDeclaration, error) {
	const op = "ListFleetNodeDeclarations"
	ctx, tenantID, kv, err := s.begin(ctx, op, tenantID)
	if err != nil {
		return nil, err
	}
	_, register, err := readFleetNodeRegister(ctx, kv, op, tenantID)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(register.Declarations, func(a, b FleetNodeDeclaration) int { return strings.Compare(a.Name, b.Name) })
	return register.Declarations, nil
}

// DeleteFleetNodeDeclaration implements FleetNodeDeclarationService.
func (s *fleetNodeDeclarationService) DeleteFleetNodeDeclaration(ctx context.Context, tenantID, id string) error {
	const op = "DeleteFleetNodeDeclaration"
	ctx, tenantID, kv, err := s.begin(ctx, op, tenantID)
	if err != nil {
		return err
	}
	return updateFleetNodeRegister(ctx, kv, op, tenantID, func(register *fleetNodeRegister) error {
		i := slices.IndexFunc(register.Declarations, func(d FleetNodeDeclaration) bool { return d.ID == id })
		if i < 0 {
			return fleetNodeDeclarationError(errors.ErrNotFound, op, fmt.Errorf("%w: %q", ErrFleetNodeDeclarationNotFound, id))
		}
		register.Declarations = slices.Delete(register.Declarations, i, i+1)
		return nil
	})
}
