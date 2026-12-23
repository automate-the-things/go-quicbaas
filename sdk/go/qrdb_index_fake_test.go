package quicbaas

import (
	"context"

	"github.com/jeremyhahn/go-qrdb/pkg/index"
	qrdbservice "github.com/jeremyhahn/go-qrdb/pkg/service"
)

// noIndexService is the QRDBIndexServicer of a qrdb node built without an
// index subsystem, for test fixtures. The pinned go-qrdb embedded transport
// requires an Index servicer, and go-qrdb's own needs a cluster host and
// shard. Every verb answers *qrdbservice.CapabilityUnsupportedError, as such
// a node does: the embedded transport carries it as a capability refusal and
// a go-qrdb DAO degrades to full scans of the fixture's KV store, so lookups
// see exactly what the fixture stored.
type noIndexService struct{}

var _ QRDBIndexServicer = noIndexService{}

func errNoIndexSubsystem() error {
	return &qrdbservice.CapabilityUnsupportedError{Message: "index subsystem not configured"}
}

func (noIndexService) CreateIndex(context.Context, string, string, index.IndexConfig) error {
	return errNoIndexSubsystem()
}

func (noIndexService) DropIndex(context.Context, string) error {
	return errNoIndexSubsystem()
}

func (noIndexService) DropOwnedIndex(context.Context, string, string) error {
	return errNoIndexSubsystem()
}

func (noIndexService) Query(context.Context, string, []byte) ([][]byte, error) {
	return nil, errNoIndexSubsystem()
}

func (noIndexService) Scan(context.Context, string, []byte, []byte) (map[string][][]byte, error) {
	return nil, errNoIndexSubsystem()
}

func (noIndexService) ListIndexes(context.Context) ([]string, error) {
	return nil, errNoIndexSubsystem()
}
