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

//go:build vector && qrdb_vector

package server

import (
	"context"
	"testing"

	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestQRDBRAG_ColonIDPairsCannotShareChunkKeys: go-qrdb joins namespace and
// document ID with a colon in the chunk keys it writes, so "a:b"/"c" and
// "a"/"b:c" would name the same keys. The node cannot change go-qrdb's
// format, so it refuses both pairs, on ingest and on delete, before any
// write, with a typed error naming the offending field.
func TestQRDBRAG_ColonIDPairsCannotShareChunkKeys(t *testing.T) {
	require.Equal(t, qrdbRAGChunkKey("a:b", "c", 0), qrdbRAGChunkKey("a", "b:c", 0),
		"the go-qrdb key format is ambiguous for these pairs")

	for _, tc := range []struct{ namespace, docID, field string }{
		{"a:b", "c", "namespace"},
		{"a", "b:c", "document ID"},
	} {
		svc, vec, kv := qrdbRAGTestStores()
		_, err := svc.IngestDocument(context.Background(), &qrdbservice.IngestDocumentRequest{
			DocumentID: tc.docID,
			Text:       qrdbRAGTwoParagraphs,
			Namespace:  tc.namespace,
		})
		var invalid *qrdbRAGInvalidIDError
		require.ErrorAs(t, err, &invalid, "ingest %q/%q", tc.namespace, tc.docID)
		assert.Equal(t, tc.field, invalid.Field)
		assert.Empty(t, qrdbRAGTestKeys(kv, ""), "ingest %q/%q wrote no key", tc.namespace, tc.docID)
		assert.Empty(t, qrdbRAGTestVectorIDs(vec), "ingest %q/%q wrote no vector", tc.namespace, tc.docID)

		_, err = svc.DeleteDocument(context.Background(), &qrdbservice.DeleteRAGDocumentRequest{DocumentID: tc.docID, Namespace: tc.namespace})
		var del *qrdbservice.RAGDeleteError
		require.ErrorAs(t, err, &del, "delete %q/%q", tc.namespace, tc.docID)
		require.ErrorAs(t, del.Cause, &invalid, "delete %q/%q", tc.namespace, tc.docID)
		assert.Equal(t, tc.field, invalid.Field)
	}

	// IDs without the separator keep distinct keys.
	assert.NotEqual(t, qrdbRAGChunkKey("a", "bc", 0), qrdbRAGChunkKey("ab", "c", 0))
	require.NoError(t, qrdbRAGCheckIDs("a", "bc"))
}
