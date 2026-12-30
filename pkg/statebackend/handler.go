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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"

	"github.com/jeremyhahn/go-quicbaas/pkg/catalog"
	"github.com/jeremyhahn/go-quicbaas/pkg/interfaces"
	"github.com/jeremyhahn/go-quicbaas/pkg/internal/objectscope"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

const (
	// methodLock is the HTTP method that takes a state's lock.
	methodLock = "LOCK"
	// methodUnlock is the HTTP method that releases a state's lock.
	methodUnlock = "UNLOCK"

	// stateNamespace is the object-storage namespace that holds states: a
	// reserved one, which no ordinary object can carry and which only a
	// request marked by objectscope.WithStateScope may write.
	stateNamespace = objectscope.StateNamespace

	// defaultMaxStateBytes is the state size limit when Config sets none.
	defaultMaxStateBytes int64 = 64 << 20

	// maxLockInfoBytes bounds a LOCK or UNLOCK body.
	maxLockInfoBytes = 64 << 10

	// lockIDParam is the query parameter of a POST naming its lock id.
	lockIDParam = "ID"

	stateContentType = "application/json"
)

// validName is the shape of a state name.
var validName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// tenantFunc returns the authenticated tenant of a request, or an error (or
// an empty tenant) when it carries none.
type tenantFunc func(r *http.Request) (string, error)

// Config is what NewHandler needs.
type Config struct {
	// Objects stores the state blobs.
	Objects service.ObjectStorageService
	// CatalogKV is the KV that Objects' catalog runs on. The state locks
	// and write guards are records in it (NewCatalogLockStore), so that a
	// state write's catalog transaction can be conditional on its write
	// guard; a lock store kept anywhere else cannot be.
	CatalogKV catalog.KV
	// Tenant returns the authenticated tenant of a request.
	Tenant tenantFunc
	// Name returns the state name a request addresses, such as the {name}
	// path parameter of its route.
	Name func(r *http.Request) string
	// MaxStateBytes bounds a POST body; zero means DefaultMaxStateBytes.
	MaxStateBytes int64
	// Logger, when set, receives one error line for each request answered
	// with a 5xx status, naming its cause; nil logs nothing.
	Logger interfaces.Logger
}

// handler serves the OpenTofu http state backend protocol for one state.
type handler struct {
	objects  service.ObjectStorageService
	locks    *locker
	tenant   tenantFunc
	name     func(r *http.Request) string
	maxState int64
	logger   interfaces.Logger
}

// NewHandler returns the http.Handler of the OpenTofu http state backend
// protocol over cfg's object store, with its locks kept in the KV of that
// store's catalog.
func NewHandler(cfg Config) (http.Handler, error) {
	if cfg.CatalogKV == nil {
		return nil, errors.New("statebackend: no catalog KV")
	}
	locks, err := NewCatalogLockStore(cfg.CatalogKV)
	if err != nil {
		return nil, fmt.Errorf("statebackend: lock store: %w", err)
	}
	return newHandler(cfg, locks)
}

// newHandler returns the handler over cfg with its locks in locks.
func newHandler(cfg Config, locks LockStore) (*handler, error) {
	if cfg.Objects == nil {
		return nil, errors.New("statebackend: no object storage service")
	}
	if locks == nil {
		return nil, errors.New("statebackend: no lock store")
	}
	if cfg.Tenant == nil {
		return nil, errors.New("statebackend: no tenant function")
	}
	if cfg.Name == nil {
		return nil, errors.New("statebackend: no state name function")
	}
	maxState := cfg.MaxStateBytes
	if maxState <= 0 {
		maxState = defaultMaxStateBytes
	}
	return &handler{
		objects:  cfg.Objects,
		locks:    newLocker(locks),
		tenant:   cfg.Tenant,
		name:     cfg.Name,
		maxState: maxState,
		logger:   cfg.Logger,
	}, nil
}

// objectKey is the object-storage key of a state. The object-storage
// service scopes it by the request's tenant.
func objectKey(name string) string {
	return stateNamespace + ":" + name
}

// ServeHTTP answers one request on the state its Name function returns.
func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := h.name(r)
	if !validName.MatchString(name) {
		h.writeError(w, r, errInvalidName)
		return
	}
	tenant, err := h.tenant(r)
	if err != nil || tenant == "" {
		h.writeError(w, r, errNoTenant)
		return
	}
	switch r.Method {
	case http.MethodGet:
		h.get(w, r, tenant, name)
	case http.MethodPost:
		h.post(w, r, tenant, name)
	case http.MethodDelete:
		h.delete(w, r, tenant, name)
	case methodLock:
		h.lock(w, r, tenant, name)
	case methodUnlock:
		h.unlock(w, r, tenant, name)
	default:
		w.Header().Set("Allow", "GET, POST, DELETE, LOCK, UNLOCK")
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
	}
}

func (h *handler) get(w http.ResponseWriter, r *http.Request, tenant, name string) {
	resp, err := h.objects.GetObject(r.Context(), &service.GetObjectRequest{
		Key:      objectKey(name),
		TenantID: tenant,
	})
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", stateContentType)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(resp.Value)
}

func (h *handler) post(w http.ResponseWriter, r *http.Request, tenant, name string) {
	// The body is read before the lock check: the check and the commit run
	// together under the write guard, so a slow body cannot hold a lock
	// check open while another apply takes the lock.
	body, err := readLimited(r.Body, h.maxState, errStateTooLarge)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	id := r.URL.Query().Get(lockIDParam)
	err = h.locks.serialize(r.Context(), tenant, name, func(ctx context.Context) error {
		if err := h.locks.admits(ctx, tenant, name, id); err != nil {
			return err
		}
		// The guard is fenced at commit time, after the blob is written and
		// just before the catalog entry is stored.
		_, err := h.objects.PutObject(objectscope.WithCommitCheck(objectscope.WithStateScope(ctx), h.locks.fence), &service.PutObjectRequest{
			Key:         objectKey(name),
			Value:       body,
			ContentType: stateContentType,
			TenantID:    tenant,
		})
		return err
	})
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (h *handler) delete(w http.ResponseWriter, r *http.Request, tenant, name string) {
	id := r.URL.Query().Get(lockIDParam)
	err := h.locks.serialize(r.Context(), tenant, name, func(ctx context.Context) error {
		if err := h.locks.admits(ctx, tenant, name, id); err != nil {
			return err
		}
		// The guard is fenced at commit time, just before the catalog entry
		// is removed.
		_, err := h.objects.DeleteObject(objectscope.WithCommitCheck(objectscope.WithStateScope(ctx), h.locks.fence), &service.DeleteObjectRequest{
			Key:      objectKey(name),
			TenantID: tenant,
		})
		if err != nil && !service.IsNotFound(err) {
			return err
		}
		return nil
	})
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (h *handler) lock(w http.ResponseWriter, r *http.Request, tenant, name string) {
	body, err := readLimited(r.Body, maxLockInfoBytes, errInvalidLockInfo)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	info, err := parseLockInfo(body)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	err = h.locks.serialize(r.Context(), tenant, name, func(ctx context.Context) error {
		return h.locks.acquire(ctx, tenant, name, info)
	})
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// unlock releases the lock its body names, and only that lock. An empty
// body, which tofu force-unlock sends, releases the lock the state holds,
// whoever took it: the route has already required a verified client
// certificate, the state's tenant and objstore:put. A body that is not
// empty and names no lock is refused as invalid lock info (400).
func (h *handler) unlock(w http.ResponseWriter, r *http.Request, tenant, name string) {
	body, err := readLimited(r.Body, maxLockInfoBytes, errInvalidLockInfo)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	release := h.locks.forceRelease
	if len(body) > 0 {
		info, err := parseLockInfo(body)
		if err != nil {
			h.writeError(w, r, err)
			return
		}
		release = func(ctx context.Context, tenant, name string) error {
			return h.locks.release(ctx, tenant, name, info.ID)
		}
	}
	err = h.locks.serialize(r.Context(), tenant, name, func(ctx context.Context) error {
		return release(ctx, tenant, name)
	})
	if err != nil {
		h.writeError(w, r, err)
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
		// The server's own body limit can be lower than limit: a body it
		// cuts off is too large as well, not a server error.
		var cut *http.MaxBytesError
		if errors.As(err, &cut) {
			return nil, tooLarge
		}
		return nil, fmt.Errorf("statebackend: read body: %w", err)
	}
	if int64(len(data)) > limit {
		return nil, tooLarge
	}
	return data, nil
}

// writeError answers r with err's status: 423 with the holder's lock info
// for a held lock, and a status without internal detail for the rest. A 5xx
// answer is logged once with its cause; the client gets only the status
// text.
func (h *handler) writeError(w http.ResponseWriter, r *http.Request, err error) {
	var locked *lockedError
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
	status := statusOf(err)
	if status >= http.StatusInternalServerError {
		h.logFailure(r, status, err)
	}
	http.Error(w, http.StatusText(status), status)
}

// logFailure logs a request answered with a 5xx status: its method, state
// name, tenant, status and error. No body, lock id, query or header is
// logged.
func (h *handler) logFailure(r *http.Request, status int, err error) {
	if h.logger == nil {
		return
	}
	tenant, _ := h.tenant(r)
	h.logger.Error("state backend request failed",
		"method", r.Method,
		"state", h.name(r),
		"tenant", tenant,
		"status", status,
		"error", err.Error())
}

// statusOf returns the HTTP status of a handler error.
func statusOf(err error) int {
	var locked *lockedError
	switch {
	case err == nil:
		return http.StatusOK
	case errors.As(err, &locked):
		return http.StatusLocked
	case errors.Is(err, errInvalidName), errors.Is(err, errInvalidLockInfo):
		return http.StatusBadRequest
	case errors.Is(err, errNoTenant):
		return http.StatusForbidden
	case errors.Is(err, errLockNotHeld):
		return http.StatusConflict
	case errors.Is(err, errStateTooLarge):
		return http.StatusRequestEntityTooLarge
	case errors.Is(err, errGuardBusy), errors.Is(err, errGuardLost), errors.Is(err, catalog.ErrCommitExpectationFailed):
		return http.StatusServiceUnavailable
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		// The node is stopping, or the request ran out of time.
		return http.StatusServiceUnavailable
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
