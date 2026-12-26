//go:build !integration && (vector || timeseries)

package server

import (
	"context"
	"sync"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"
	qrdbnode "github.com/jeremyhahn/go-qrdb/sdk/go/node"
)

// identityRecorder wraps the node's context binder -- the hook go-qrdb's
// embedded client runs on every call before it acts -- and records the
// identity each call arrives with, so a test can see which identity a call
// reached go-qrdb's client with. What it binds is the wrapped binder's.
type identityRecorder struct {
	mu       sync.Mutex
	subjects []string
	tenants  []string
}

func (r *identityRecorder) binder(inner serviceContextFunc) qrdbnode.NodeOption {
	return qrdbnode.WithContextBinder(func(ctx context.Context) (context.Context, error) {
		subject := ""
		if identity := qrdbsdk.IdentityFromContext(ctx); identity != nil {
			subject = identity.Subject
		}
		tenant, _ := qrdbsdk.TenantFromContext(ctx)
		r.mu.Lock()
		r.subjects = append(r.subjects, subject)
		r.tenants = append(r.tenants, tenant)
		r.mu.Unlock()
		return inner(ctx)
	})
}

// reset forgets every call recorded so far.
func (r *identityRecorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.subjects, r.tenants = nil, nil
}

func (r *identityRecorder) seen() (subjects, tenants []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.subjects...), append([]string(nil), r.tenants...)
}
