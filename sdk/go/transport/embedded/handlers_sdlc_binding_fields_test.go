// Copyright (c) 2026 Jeremy Hahn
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

package embedded

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	pkgsdlc "github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/sdlc"
)

// bindingFieldsLeftOut are the fields of the engine's binding that the SDK's
// type and the protobuf message do not carry, each with its reason. A new
// field of the engine's binding is carried on every path or stands here.
var bindingFieldsLeftOut = map[string]string{
	"modules":                 "set over REST and MCP only; the SDK and gRPC have no type for it",
	"readiness":               "set over REST and MCP only; the SDK and gRPC have no type for it",
	"provisioned_webhook_url": "written by the service, never by a caller",
	"epoch":                   "written by the service, never by a caller",
	"write_token":             "written by the service, never by a caller",
}

// bindingProtoNames are the fields the protobuf message carries under another
// name than the JSON one.
var bindingProtoNames = map[string]string{
	"created_at": "created_at_unix",
	"updated_at": "updated_at_unix",
}

// tagNames returns the names a struct's fields have under one tag, without
// the fields the tag leaves out.
func tagNames(typ reflect.Type, tag string) map[string]reflect.Type {
	names := map[string]reflect.Type{}
	for i := range typ.NumField() {
		field := typ.Field(i)
		name, _, _ := strings.Cut(field.Tag.Get(tag), ",")
		if name != "" && name != "-" {
			names[name] = field.Type
		}
	}
	return names
}

// TestSDLCBinding_EveryPathCarriesEveryField holds the binding's types
// together. A bind replaces the whole record, so a field that one of them
// lacks is cleared by a read, a change and a bind over that path.
func TestSDLCBinding_EveryPathCarriesEveryField(t *testing.T) {
	engine := tagNames(reflect.TypeFor[pkgsdlc.ProjectBinding](), "json")
	sdkJSON := tagNames(reflect.TypeFor[sdlc.ProjectBinding](), "json")
	sdkYAML := tagNames(reflect.TypeFor[sdlc.ProjectBinding](), "yaml")
	message := (&pb.ProjectBinding{}).ProtoReflect().Descriptor().Fields()
	for name := range engine {
		if bindingFieldsLeftOut[name] != "" {
			continue
		}
		if sdkJSON[name] == nil {
			t.Errorf("the SDK's ProjectBinding has no field with the JSON name %q", name)
		}
		if sdkYAML[name] == nil {
			t.Errorf("the SDK's ProjectBinding has no field with the YAML name %q", name)
		}
		wire := name
		if renamed := bindingProtoNames[name]; renamed != "" {
			wire = renamed
		}
		if message.ByName(protoreflect.Name(wire)) == nil {
			t.Errorf("the protobuf ProjectBinding has no field %q", wire)
		}
	}
	for name := range bindingFieldsLeftOut {
		if engine[name] == nil {
			t.Errorf("the list of fields left out names %q, which the engine's binding does not have", name)
		}
		if sdkJSON[name] != nil || message.ByName(protoreflect.Name(name)) != nil {
			t.Errorf("the list of fields left out names %q, which the SDK or the protobuf message carries", name)
		}
	}
}

// TestSDLCBinding_EveryPathCarriesEveryPolicyField is the same check inside
// the three policies a project's sessions run under.
func TestSDLCBinding_EveryPathCarriesEveryPolicyField(t *testing.T) {
	engine := tagNames(reflect.TypeFor[pkgsdlc.ProjectBinding](), "json")
	sdkJSON := tagNames(reflect.TypeFor[sdlc.ProjectBinding](), "json")
	sdkYAML := tagNames(reflect.TypeFor[sdlc.ProjectBinding](), "yaml")
	message := (&pb.ProjectBinding{}).ProtoReflect().Descriptor().Fields()
	for _, policy := range []string{"telemetry", "managed_settings", "security_scan"} {
		wire := message.ByName(protoreflect.Name(policy))
		if sdkJSON[policy] == nil || sdkYAML[policy] == nil || wire == nil || wire.Message() == nil {
			t.Errorf("the SDK or the protobuf binding has no %q", policy)
			continue
		}
		for name := range tagNames(engine[policy], "json") {
			if tagNames(sdkJSON[policy], "json")[name] == nil || tagNames(sdkYAML[policy], "yaml")[name] == nil {
				t.Errorf("the SDK's %s has no field %q", policy, name)
			}
			if wire.Message().Fields().ByName(protoreflect.Name(name)) == nil {
				t.Errorf("the protobuf %s has no field %q", policy, name)
			}
		}
	}
}

// sessionPolicies are the three policies as a caller writes them.
const sessionPolicies = `{
	"telemetry": {"endpoint": "https://otel.example.test:4318", "protocol": "http/json"},
	"managed_settings": {"deny": ["WebFetch", "Bash(curl:*)"]},
	"security_scan": {"weekly": true, "labels": ["security"]}
}`

// TestSDLCEmbedded_TheSessionPoliciesSurviveARebind binds the three policies
// through a real service, reads them back and binds what was read.
func TestSDLCEmbedded_TheSessionPoliciesSurviveARebind(t *testing.T) {
	tr, _, binding := newSDLCBindRig(t)
	ctx := context.Background()
	if err := json.Unmarshal([]byte(sessionPolicies), &binding); err != nil {
		t.Fatal(err)
	}
	var want pkgsdlc.ProjectBinding
	if err := json.Unmarshal([]byte(sessionPolicies), &want); err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"bind", "rebind"} {
		if _, err := tr.Request(ctx, "quicbaas.SDLC", "Bind",
			&sdlc.BindRequest{TenantID: "tenant-a", ProjectID: "p1", Binding: binding}); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		read, err := tr.Request(ctx, "quicbaas.SDLC", "Binding", &sdlc.GetBindingRequest{TenantID: "tenant-a", ProjectID: "p1"})
		if err != nil {
			t.Fatalf("Binding after the %s: %v", step, err)
		}
		binding = *read.(*sdlc.ProjectBinding)
		raw, err := json.Marshal(binding)
		if err != nil {
			t.Fatal(err)
		}
		var got pkgsdlc.ProjectBinding
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if got.Telemetry != want.Telemetry {
			t.Errorf("telemetry after the %s = %+v, want %+v", step, got.Telemetry, want.Telemetry)
		}
		if !reflect.DeepEqual(got.ManagedSettings, want.ManagedSettings) {
			t.Errorf("managed_settings after the %s = %+v, want %+v", step, got.ManagedSettings, want.ManagedSettings)
		}
		if !reflect.DeepEqual(got.SecurityScan, want.SecurityScan) {
			t.Errorf("security_scan after the %s = %+v, want %+v", step, got.SecurityScan, want.SecurityScan)
		}
	}
}

// TestSDLCEmbedded_ABindingWithoutTheSessionPoliciesNamesNone: a binding that
// sets none of the three reads back as it did before they were carried.
func TestSDLCEmbedded_ABindingWithoutTheSessionPoliciesNamesNone(t *testing.T) {
	raw, err := json.Marshal(sdlcBindingFromDomain(sdlcBindingToDomain(&sdlc.ProjectBinding{ProjectID: "p1"})))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"telemetry", "managed_settings", "security_scan"} {
		if strings.Contains(string(raw), name) {
			t.Errorf("a binding without policies names %s: %s", name, raw)
		}
	}
}
