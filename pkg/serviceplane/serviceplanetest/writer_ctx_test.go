package serviceplanetest

import (
	"context"

	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
)

// apiCtx is the context of a caller of the services API: it carries the
// api writer class every class write now needs.
func apiCtx() context.Context {
	return writerclass.WithWriter(context.Background(), writerclass.Record{Class: writerclass.ClassAPI})
}
