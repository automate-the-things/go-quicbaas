// Package callertest gives the tests of the service plane and of its
// sub-packages the context of a caller. It imports nothing of the plane, so
// the plane's own in-package tests use it too.
package callertest

import (
	"context"

	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
)

// APIContext is the context of a caller of the services API: it carries the
// api writer class every class write needs.
func APIContext() context.Context {
	return writerclass.WithWriter(context.Background(), writerclass.Record{Class: writerclass.ClassAPI})
}
