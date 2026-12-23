package grpc

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// qrdbRAGGrants is the permission go-qrdb's qrdb.proto declares for each RAG
// RPC, the same one REST requires for the verb.
var qrdbRAGGrants = map[string]methodPermission{
	"/qrdb.v1.QRDBService/RAGIngestDocument": {"rag", "ingest"},
	"/qrdb.v1.QRDBService/RAGQuery":          {"rag", "query"},
	"/qrdb.v1.QRDBService/RAGDeleteDocument": {"rag", "delete_document"},
	"/qrdb.v1.QRDBService/RAGListDocuments":  {"rag", "list_documents"},
}

// The go-qrdb RAG RPCs served on the Unix socket require their declared rag
// permission: they are mapped (not default-denied as unmapped), never public,
// and the interceptor admits a holder and refuses a caller without it.
func TestAuthzMapping_QRDBRAGRPCs(t *testing.T) {
	for method, want := range qrdbRAGGrants {
		resource, action, ok := grpcResourceAndAction(method)
		assert.True(t, ok, "%s must be mapped", method)
		assert.Equal(t, want.resource, resource, method)
		assert.Equal(t, want.action, action, method)
		assert.False(t, isPublicGRPCMethod(method), "%s must not be public", method)
	}
	requireGRPCGrantEnforced(t, qrdbRAGGrants)
}
