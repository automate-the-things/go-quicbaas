package descriptor_test

import (
	"errors"
	"testing"

	quicbaas "github.com/jeremyhahn/go-quicbaas/sdk/go"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/descriptor"
)

// TestParseThroughTheSDK registers a kind and parses with the SDK's names
// alone, as a downstream host does.
func TestParseThroughTheSDK(t *testing.T) {
	type spec struct {
		SizeBytes int64 `json:"sizeBytes"`
	}
	reg, err := descriptor.NewRegistry(&descriptor.TypedKind[spec]{
		Version: descriptor.APIVersion, KindName: descriptor.KindVolume, WriterClass: quicbaas.WriterClassDescriptor,
	})
	if err != nil {
		t.Fatal(err)
	}
	head := "apiVersion: quicbaas/v1\nmetadata: {name: data}\n"
	doc, _, err := reg.Parse([]byte(head + "kind: Volume\nspec: {sizeBytes: 1}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := doc.Ref().FullName(); got != "data."+descriptor.DefaultNamespace {
		t.Fatalf("full name %q", got)
	}

	var invalid *descriptor.ValidationError
	if _, _, err = reg.Parse([]byte(head + "kind: Volume\nspec: {size: 1}\n")); !errors.As(err, &invalid) || invalid.Field != "spec.size" {
		t.Fatalf("want a refusal at spec.size, got %v", err)
	}
	var unregistered *descriptor.UnregisteredKindError
	if _, _, err = reg.Parse([]byte(head + "kind: Job\nspec: {}\n")); !errors.As(err, &unregistered) || unregistered.Kind != descriptor.KindJob {
		t.Fatalf("want UnregisteredKindError for Job, got %v", err)
	}
}
