package descriptor

import (
	"encoding/json"

	"github.com/jeremyhahn/go-quicbaas/pkg/provenance"
)

// OwnerRef names the object a controller-class object was created for.
type OwnerRef struct {
	Kind     string `json:"kind"`
	FullName string `json:"fullName"`
}

// Writer is the writer-class record every stored object carries (§1.4).
// Owner is set only for class controller.
type Writer struct {
	Class WriterClass `json:"class"`
	Owner *OwnerRef   `json:"owner,omitempty"`
}

// Object is one stored object of a tenant's desired state.
type Object struct {
	Ref    Ref    `json:"ref"`
	Writer Writer `json:"writer"`
	// Document is the validated document in its canonical JSON form.
	Document json.RawMessage `json:"document"`
	// Envelope is the signed envelope the document was applied from; it is
	// nil for an object no descriptor wrote.
	Envelope *provenance.Envelope `json:"envelope,omitempty"`

	// Set is the descriptor set that declares the object.
	Set string `json:"set,omitempty"`
	// Generation is the generation of the set that last changed the object.
	Generation uint64 `json:"generation,omitempty"`
	// Deleting marks an object its set pruned: the record stays until the
	// kind reports the running object gone.
	Deleting bool `json:"deleting,omitempty"`

	// revision is the stored value this object was read as; a write of the
	// object is a compare-and-swap against it. Nil for a new object.
	revision []byte
}

// setRecord is a descriptor set's own record. Every apply that changes the
// set raises its generation, so of two applies that read one generation
// exactly one commits.
type setRecord struct {
	Name       string `json:"name"`
	Generation uint64 `json:"generation"`

	// revision is the stored value read; nil for a set never applied.
	revision []byte
}
