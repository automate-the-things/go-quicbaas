package server

import (
	"context"

	"github.com/jeremyhahn/go-quicbaas/pkg/writerclass"
)

// servicesAPICtx is the context of a caller of the services API: it
// carries the api writer class every service-plane class write needs.
func servicesAPICtx() context.Context {
	return writerclass.WithWriter(context.Background(), writerclass.Record{Class: writerclass.ClassAPI})
}
