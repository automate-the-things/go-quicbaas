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

// Package statebackend serves the OpenTofu http state backend protocol:
// GET reads the state, POST writes it with the lock id as the ID query
// parameter, DELETE removes it, and LOCK and UNLOCK take and release the
// lock. The state is stored through the object-storage service and the lock
// is a compare-and-swap record in a LockStore; the package fixes no
// encryption, leaving at-rest protection to the object store.
package statebackend

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"

	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

const (
	// MethodLock is the HTTP method that takes a state's lock.
	MethodLock = "LOCK"
	// MethodUnlock is the HTTP method that releases a state's lock.
	MethodUnlock = "UNLOCK"

	// StateNamespace is the object-storage namespace that holds states.
	StateNamespace = "tfstate"

	// DefaultMaxStateBytes is the state size limit when Config sets none.
	DefaultMaxStateBytes int64 = 64 << 20

	// maxLockInfoBytes bounds a LOCK or UNLOCK body.
	maxLockInfoBytes = 64 << 10

	// lockIDParam is the query parameter of a POST naming its lock id.
	lockIDParam = "ID"

	stateContentType = "application/json"
)

// validName is the shape of a state name.
var validName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// TenantFunc returns the authenticated tenant of a request, or an error (or
// an empty tenant) when it carries none.
type TenantFunc func(r *http.Request) (string, error)

// Config is what NewHandler needs.
type Config struct {
	// Objects stores the state blobs.
	Objects service.ObjectStorageService
	// Locks arbitrates the state locks.
	Locks LockStore
	// Tenant returns the authenticated tenant of a request.
	Tenant TenantFunc
	// MaxStateBytes bounds a POST body; zero means DefaultMaxStateBytes.
	MaxStateBytes int64
}

// Handler serves the OpenTofu http state backend protocol for one state.
type Handler struct {
	objects  service.ObjectStorageService
	locks    *locker
	tenant   TenantFunc
	maxState int64
}

// NewHandler returns a Handler over cfg's object store and lock store.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Objects == nil {
		return nil, errors.New("statebackend: no object storage service")
	}
	if cfg.Locks == nil {
		return nil, errors.New("statebackend: no lock store")
	}
	if cfg.Tenant == nil {
		return nil, errors.New("statebackend: no tenant function")
	}
	maxState := cfg.MaxStateBytes
	if maxState <= 0 {
		maxState = DefaultMaxStateBytes
	}
	return &Handler{
		objects:  cfg.Objects,
		locks:    &locker{store: cfg.Locks},
		tenant:   cfg.Tenant,
		maxState: maxState,
	}, nil
}

// objectKey is the object-storage key of a state. The object-storage
// service scopes it by the request's tenant.
func objectKey(name string) string {
	return StateNamespace + ":" + name
}

// Serve answers one request on the state called name.
func (h *Handler) Serve(w http.ResponseWriter, r *http.Request, name string) {
	if !validName.MatchString(name) {
		writeError(w, ErrInvalidName)
		return
	}
	tenant, err := h.tenant(r)
	if err != nil || tenant == "" {
		writeError(w, ErrNoTenant)
		return
	}
	switch r.Method {
	case http.MethodGet:
		h.get(w, r, tenant, name)
	case http.MethodPost:
		h.post(w, r, tenant, name)
	case http.MethodDelete:
		h.delete(w, r, tenant, name)
	case MethodLock:
		h.lock(w, r, tenant, name)
	case MethodUnlock:
		h.unlock(w, r, tenant, name)
	default:
		w.Header().Set("Allow", "GET, POST, DELETE, LOCK, UNLOCK")
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
	}
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request, tenant, name string) {
	resp, err := h.objects.GetObject(r.Context(), &service.GetObjectRequest{
		Key:      objectKey(name),
		TenantID: tenant,
	})
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", stateContentType)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(resp.Value)
}

func (h *Handler) post(w http.ResponseWriter, r *http.Request, tenant, name string) {
	ctx := r.Context()
	if err := h.locks.admits(ctx, tenant, name, r.URL.Query().Get(lockIDParam)); err != nil {
		writeError(w, err)
		return
	}
	body, err := readLimited(r.Body, h.maxState, ErrStateTooLarge)
	if err != nil {
		writeError(w, err)
		return
	}
	if _, err := h.objects.PutObject(ctx, &service.PutObjectRequest{
		Key:         objectKey(name),
		Value:       body,
		ContentType: stateContentType,
		TenantID:    tenant,
	}); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (h *Handler) delete(w http.ResponseWriter, r *http.Request, tenant, name string) {
	ctx := r.Context()
	if err := h.locks.admits(ctx, tenant, name, r.URL.Query().Get(lockIDParam)); err != nil {
		writeError(w, err)
		return
	}
	_, err := h.objects.DeleteObject(ctx, &service.DeleteObjectRequest{
		Key:      objectKey(name),
		TenantID: tenant,
	})
	if err != nil && !service.IsNotFound(err) {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (h *Handler) lock(w http.ResponseWriter, r *http.Request, tenant, name string) {
	body, err := readLimited(r.Body, maxLockInfoBytes, ErrInvalidLockInfo)
	if err != nil {
		writeError(w, err)
		return
	}
	info, err := ParseLockInfo(body)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := h.locks.acquire(r.Context(), tenant, name, info); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// unlock releases the lock. A body naming lock info releases only that
// lock; an empty body, which a force-unlock sends, releases the held one.
func (h *Handler) unlock(w http.ResponseWriter, r *http.Request, tenant, name string) {
	body, err := readLimited(r.Body, maxLockInfoBytes, ErrInvalidLockInfo)
	if err != nil {
		writeError(w, err)
		return
	}
	id := ""
	if len(body) > 0 {
		info, err := ParseLockInfo(body)
		if err != nil {
			writeError(w, err)
			return
		}
		id = info.ID
	}
	if err := h.locks.release(r.Context(), tenant, name, id); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// readLimited reads at most limit bytes of body, returning tooLarge when it
// holds more.
func readLimited(body io.Reader, limit int64, tooLarge error) ([]byte, error) {
	if body == nil {
		return nil, nil
	}
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("statebackend: read body: %w", err)
	}
	if int64(len(data)) > limit {
		return nil, tooLarge
	}
	return data, nil
}

// writeError answers err with its status: 423 with the holder's lock info
// for a held lock, and a status without internal detail for the rest.
func writeError(w http.ResponseWriter, err error) {
	var locked *LockedError
	if errors.As(err, &locked) {
		holder := locked.Holder
		if holder == nil {
			holder = &LockInfo{}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusLocked)
		_ = json.NewEncoder(w).Encode(holder)
		return
	}
	status := StatusOf(err)
	http.Error(w, http.StatusText(status), status)
}

// StatusOf returns the HTTP status of a handler error.
func StatusOf(err error) int {
	var locked *LockedError
	switch {
	case err == nil:
		return http.StatusOK
	case errors.As(err, &locked):
		return http.StatusLocked
	case errors.Is(err, ErrInvalidName), errors.Is(err, ErrInvalidLockInfo):
		return http.StatusBadRequest
	case errors.Is(err, ErrNoTenant):
		return http.StatusForbidden
	case errors.Is(err, ErrLockNotHeld):
		return http.StatusConflict
	case errors.Is(err, ErrStateTooLarge):
		return http.StatusRequestEntityTooLarge
	case service.IsNotFound(err):
		return http.StatusNotFound
	case service.IsForbidden(err), service.IsUnauthorized(err):
		return http.StatusForbidden
	case service.IsInvalidInput(err):
		return http.StatusBadRequest
	case service.IsUnavailable(err), service.IsTimeout(err):
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}
