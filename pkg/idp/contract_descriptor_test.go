package idp

import (
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"

	idpv1 "github.com/jeremyhahn/go-quicbaas/api/proto/idp"
)

// roleFields walks msg and every message it reaches through its fields (map
// values and oneof members included) and returns the full names of the
// fields whose name mentions a role, and the names of every field it read.
func roleFields(msg protoreflect.MessageDescriptor) (roles, visited []string) {
	seen := map[protoreflect.FullName]bool{}
	var walk func(protoreflect.MessageDescriptor)
	walk = func(m protoreflect.MessageDescriptor) {
		if seen[m.FullName()] {
			return
		}
		seen[m.FullName()] = true
		fields := m.Fields()
		for i := range fields.Len() {
			f := fields.Get(i)
			visited = append(visited, string(f.FullName()))
			if strings.Contains(strings.ToLower(string(f.Name())), "role") {
				roles = append(roles, string(f.FullName()))
			}
			if f.IsMap() {
				f = f.MapValue()
			}
			if f.Message() != nil {
				walk(f.Message())
			}
		}
	}
	walk(msg)
	return roles, visited
}

// TestIdentityProvider_NoResponseCarriesARole: a provider returns claims only,
// so no message any IdentityProvider rpc returns, at any depth, has a field
// that names a role.
func TestIdentityProvider_NoResponseCarriesARole(t *testing.T) {
	svc := idpv1.File_api_proto_idp_idp_proto.Services().ByName("IdentityProvider")
	if svc == nil {
		t.Fatal("api/proto/idp declares no IdentityProvider service")
	}
	methods := svc.Methods()
	var names []string
	var visited []string
	for i := range methods.Len() {
		m := methods.Get(i)
		names = append(names, string(m.Name()))
		roles, v := roleFields(m.Output())
		visited = append(visited, v...)
		if len(roles) > 0 {
			t.Errorf("%s returns %s, which carries role fields %v", m.Name(), m.Output().FullName(), roles)
		}
	}
	slices.Sort(names)
	if want := []string{"Health", "OffboardTenant", "OnboardTenant", "VerifyLogin"}; !slices.Equal(names, want) {
		t.Errorf("IdentityProvider rpcs = %v, want %v", names, want)
	}
	// The walk reached the claims nested in VerifyLoginResponse.
	if !slices.Contains(visited, "quicbaas.idp.v1.VerifiedClaims.groups") {
		t.Errorf("walk did not reach VerifiedClaims.groups; visited %v", visited)
	}
}

// TestRoleFields_FindsNestedRole proves the walk catches a role field nested
// in a message, a map value and a oneof, so the test above can fail.
func TestRoleFields_FindsNestedRole(t *testing.T) {
	str := descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()
	msg := descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum()
	opt := descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum()
	rep := descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum()
	fdp := &descriptorpb.FileDescriptorProto{
		Name:    proto.String("roletest.proto"),
		Package: proto.String("roletest"),
		Syntax:  proto.String("proto3"),
		MessageType: []*descriptorpb.DescriptorProto{
			{
				Name: proto.String("Resp"),
				Field: []*descriptorpb.FieldDescriptorProto{
					{Name: proto.String("inner"), Number: proto.Int32(1), Label: opt, Type: msg, TypeName: proto.String(".roletest.Inner")},
					{Name: proto.String("by_name"), Number: proto.Int32(2), Label: rep, Type: msg, TypeName: proto.String(".roletest.Resp.ByNameEntry")},
					{Name: proto.String("pick"), Number: proto.Int32(3), Label: opt, Type: msg, TypeName: proto.String(".roletest.Picked"), OneofIndex: proto.Int32(0)},
				},
				NestedType: []*descriptorpb.DescriptorProto{{
					Name:    proto.String("ByNameEntry"),
					Options: &descriptorpb.MessageOptions{MapEntry: proto.Bool(true)},
					Field: []*descriptorpb.FieldDescriptorProto{
						{Name: proto.String("key"), Number: proto.Int32(1), Label: opt, Type: str},
						{Name: proto.String("value"), Number: proto.Int32(2), Label: opt, Type: msg, TypeName: proto.String(".roletest.Mapped")},
					},
				}},
				OneofDecl: []*descriptorpb.OneofDescriptorProto{{Name: proto.String("choice")}},
			},
			{Name: proto.String("Inner"), Field: []*descriptorpb.FieldDescriptorProto{{Name: proto.String("roles"), Number: proto.Int32(1), Label: rep, Type: str}}},
			{Name: proto.String("Mapped"), Field: []*descriptorpb.FieldDescriptorProto{{Name: proto.String("role_id"), Number: proto.Int32(1), Label: opt, Type: str}}},
			{Name: proto.String("Picked"), Field: []*descriptorpb.FieldDescriptorProto{{Name: proto.String("granted_role"), Number: proto.Int32(1), Label: opt, Type: str}}},
		},
	}
	fd, err := protodesc.NewFile(fdp, nil)
	if err != nil {
		t.Fatalf("build test descriptor: %v", err)
	}
	roles, _ := roleFields(fd.Messages().ByName("Resp"))
	slices.Sort(roles)
	want := []string{"roletest.Inner.roles", "roletest.Mapped.role_id", "roletest.Picked.granted_role"}
	if !slices.Equal(roles, want) {
		t.Fatalf("roleFields = %v, want %v", roles, want)
	}
}
