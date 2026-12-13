//go:build vector && qrdb_vector

package server

import (
	"hash/fnv"
	"strconv"
)

// The tests assert what go-qrdb's Ingestor left in the fake stores, so they
// name its keys and vector IDs. The node itself never computes them: it
// removes what its write journal recorded (lifecycle_qrdb_rag.go). These
// helpers are go-qrdb v0.30.1-alpha's unexported layout, for the tests only;
// TestQRDBRAG_KeyFormatsMatchGoQRDBIngestorExactly pins them to what the
// Ingestor writes.

// qrdbRAGChunkKey is go-qrdb's rag.chunkKVKey: the KV key of chunk i.
func qrdbRAGChunkKey(namespace, docID string, i int) string {
	return "rag:" + namespace + ":" + docID + ":" + strconv.Itoa(i)
}

// qrdbRAGDocMetaKey is go-qrdb's rag.docMetaKVKey: a document's metadata.
func qrdbRAGDocMetaKey(namespace, docID string) string {
	return "rag:" + namespace + ":" + docID + ":meta"
}

// qrdbRAGChunkVectorID is go-qrdb's rag.chunkVectorID: FNV-64a over the
// namespace, the document ID and the ordinal, NUL-separated.
func qrdbRAGChunkVectorID(namespace, docID string, i int) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(namespace))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(docID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strconv.Itoa(i)))
	return h.Sum64()
}
