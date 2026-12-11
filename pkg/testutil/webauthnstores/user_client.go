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

package webauthnstores

import (
	"context"
	"sort"
	"strings"
	"sync"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbtransport "github.com/jeremyhahn/go-qrdb/sdk/go/transport"
)

// UserClient is an in-memory qrdbtransport.UserClient. It implements the two
// behaviours the WebAuthn adapter depends on: an email lookup scoped to the
// tenant, and an UpdateUser that MOVES that email index with the record, which
// is what qrdb's own store does (pkg/user: TestUpdateUser_MovesTheEmailIndex).
type UserClient struct {
	mu     sync.Mutex
	nextID uint64
	users  map[uint64]*qrdbtransport.User
}

// NewUserClient returns an empty client whose first user gets id 1.
func NewUserClient() *UserClient {
	return &UserClient{nextID: 1, users: map[uint64]*qrdbtransport.User{}}
}

// userNotFoundError is the absent-record signal.
//
// IT IS THE TYPED qrdb ERROR, not a bare one with the right words in it:
// xkms classifies an absent user with errors.As on
// *qrdbtransport.UserNotFoundError, so an untyped stand-in would be unfaithful
// rather than merely loose.
type userNotFoundError struct{ lookup string }

func (e *userNotFoundError) Error() string {
	return (&qrdbtransport.UserNotFoundError{Lookup: e.lookup}).Error()
}

// Unwrap hands classifiers the typed error this fake stands in for, so
// errors.As finds it exactly as it would against a real qrdb.
func (e *userNotFoundError) Unwrap() error {
	return &qrdbtransport.UserNotFoundError{Lookup: e.lookup}
}

// UnsupportedError reports a UserClient verb this fake does not serve. The
// adapter never calls one; a test that starts to gets a named failure instead
// of a silent zero value.
type UnsupportedError struct{ Op string }

func (e *UnsupportedError) Error() string {
	return "webauthnstores.UserClient: unsupported operation: " + e.Op
}

// CreateUser stores a new active user under the next id.
func (c *UserClient) CreateUser(_ context.Context, req *qrdbtransport.CreateUserRequest) (*qrdbtransport.User, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id := c.nextID
	c.nextID++
	user := &qrdbtransport.User{
		ID:        id,
		Username:  req.Username,
		Email:     req.Email,
		Name:      req.Name,
		TenantID:  req.TenantID,
		Lifecycle: string(qrdbsdk.LifecycleActive),
	}
	c.users[id] = user
	return cloneUser(user), nil
}

// Seed stores a new active account under exactly id, with the fields
// CreateUser sets, so a test can create the qrdb account a WebAuthn user
// Save then updates. It moves nextID past id; UpdateUser stays an update of
// an existing record, never an upsert.
func (c *UserClient) Seed(id uint64, tenantID, email, displayName string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.users[id] = &qrdbtransport.User{
		ID:        id,
		Username:  email,
		Email:     email,
		Name:      displayName,
		TenantID:  tenantID,
		Lifecycle: string(qrdbsdk.LifecycleActive),
	}
	if c.nextID <= id {
		c.nextID = id + 1
	}
}

// GetUser returns the user with id.
func (c *UserClient) GetUser(_ context.Context, id uint64) (*qrdbtransport.User, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	user, ok := c.users[id]
	if !ok {
		return nil, &userNotFoundError{}
	}
	return cloneUser(user), nil
}

// GetUserByUsername returns the tenant's user with username.
func (c *UserClient) GetUserByUsername(_ context.Context, tenantID, username string) (*qrdbtransport.User, error) {
	return c.lookup(tenantID, func(u *qrdbtransport.User) bool { return u.Username == username })
}

// GetUserByEmail returns the tenant's user with email, case-insensitively.
func (c *UserClient) GetUserByEmail(_ context.Context, tenantID, email string) (*qrdbtransport.User, error) {
	return c.lookup(tenantID, func(u *qrdbtransport.User) bool {
		return strings.EqualFold(u.Email, email)
	})
}

// GetUserByCertThumbprint finds nothing: the fake keeps no cert bindings.
func (c *UserClient) GetUserByCertThumbprint(context.Context, string) (*qrdbtransport.User, error) {
	return nil, &userNotFoundError{}
}

// AddCertBinding is unsupported.
func (c *UserClient) AddCertBinding(context.Context, uint64, string, int64) (*qrdbtransport.User, error) {
	return nil, &UnsupportedError{Op: "AddCertBinding"}
}

// RemoveCertBinding is unsupported.
func (c *UserClient) RemoveCertBinding(context.Context, uint64, string) (*qrdbtransport.User, error) {
	return nil, &UnsupportedError{Op: "RemoveCertBinding"}
}

// UpdateUser replaces the non-empty fields of the record; the record keeps
// its id, so the email index moves with it.
func (c *UserClient) UpdateUser(_ context.Context, req *qrdbtransport.UpdateUserRequest) (*qrdbtransport.User, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	user, ok := c.users[req.ID]
	if !ok {
		return nil, &userNotFoundError{}
	}
	if req.Username != "" {
		user.Username = req.Username
	}
	if req.Email != "" {
		user.Email = req.Email
	}
	if req.Name != "" {
		user.Name = req.Name
	}
	return cloneUser(user), nil
}

// DeleteUser removes the user with id.
func (c *UserClient) DeleteUser(_ context.Context, id uint64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.users, id)
	return nil
}

// ListUsers returns the tenant's users (every user for an empty tenant) by id.
func (c *UserClient) ListUsers(_ context.Context, req *qrdbtransport.ListUsersRequest) (*qrdbtransport.ListUsersResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]*qrdbtransport.User, 0, len(c.users))
	for _, user := range c.users {
		if req.TenantID == "" || user.TenantID == req.TenantID {
			out = append(out, cloneUser(user))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return &qrdbtransport.ListUsersResponse{Users: out, Total: len(out)}, nil
}

// EnableUser makes the user active.
func (c *UserClient) EnableUser(_ context.Context, id uint64) error {
	return c.setLifecycle(id, qrdbsdk.LifecycleActive)
}

// DisableUser makes the user disabled.
func (c *UserClient) DisableUser(_ context.Context, id uint64) error {
	return c.setLifecycle(id, qrdbsdk.LifecycleDisabled)
}

func (c *UserClient) setLifecycle(id uint64, state qrdbsdk.Lifecycle) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	user, ok := c.users[id]
	if !ok {
		return &userNotFoundError{}
	}
	user.Lifecycle = string(state)
	return nil
}

// ActivatePending makes the user active and returns it.
func (c *UserClient) ActivatePending(ctx context.Context, id uint64) (*qrdbtransport.User, error) {
	if err := c.setLifecycle(id, qrdbsdk.LifecycleActive); err != nil {
		return nil, err
	}
	return c.GetUser(ctx, id)
}

// ActivateWithCertBinding is unsupported.
func (c *UserClient) ActivateWithCertBinding(context.Context, uint64, string, int64) (*qrdbtransport.User, error) {
	return nil, &UnsupportedError{Op: "ActivateWithCertBinding"}
}

// SuspendUser makes the user suspended.
func (c *UserClient) SuspendUser(_ context.Context, id uint64) error {
	return c.setLifecycle(id, qrdbsdk.LifecycleSuspended)
}

// UnsuspendUser makes the user active.
func (c *UserClient) UnsuspendUser(_ context.Context, id uint64) error {
	return c.setLifecycle(id, qrdbsdk.LifecycleActive)
}

func (c *UserClient) lookup(tenantID string, match func(*qrdbtransport.User) bool) (*qrdbtransport.User, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, user := range c.users {
		if tenantID != "" && user.TenantID != tenantID {
			continue
		}
		if match(user) {
			return cloneUser(user), nil
		}
	}
	return nil, &userNotFoundError{}
}

// cloneUser hands out a copy, so a caller mutating the record it read cannot
// rewrite the store behind its own back.
func cloneUser(u *qrdbtransport.User) *qrdbtransport.User {
	clone := *u
	return &clone
}

var _ qrdbtransport.UserClient = (*UserClient)(nil)
