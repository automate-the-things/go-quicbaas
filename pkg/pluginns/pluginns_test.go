package pluginns_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/pkg/pluginns"
)

func TestDerive_Ours(t *testing.T) {
	n, err := pluginns.Derive("quicbaas.okta", pluginns.PublisherOurs)
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	want := pluginns.Names{
		ID: "quicbaas.okta", Publisher: pluginns.PublisherOurs,
		ProtoPackage: "quicbaas.okta.v1", RESTPrefix: "",
		MCPToolPrefix: "quicbaas_okta_", PermissionPrefix: "ext.quicbaas.okta.",
		Role: "ext.quicbaas.okta", StoragePrefix: "ext/quicbaas.okta/",
		KeyRingPrefix: "ext/quicbaas.okta/",
	}
	if n != want {
		t.Fatalf("Derive = %+v, want %+v", n, want)
	}
}

func TestDerive_Outside(t *testing.T) {
	n, err := pluginns.Derive("com.example.billing", pluginns.PublisherOutside)
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	want := pluginns.Names{
		ID: "com.example.billing", Publisher: pluginns.PublisherOutside,
		ProtoPackage: "ext.com.example.billing.v1", RESTPrefix: "/api/v1/ext/com.example.billing/",
		MCPToolPrefix: "ext_com_example_billing_", PermissionPrefix: "ext.com.example.billing.",
		Role: "ext.com.example.billing", StoragePrefix: "ext/com.example.billing/",
		KeyRingPrefix: "ext/com.example.billing/",
	}
	if n != want {
		t.Fatalf("Derive = %+v, want %+v", n, want)
	}
}

func TestDerive_HyphenIsUnderscoreInPackage(t *testing.T) {
	n, err := pluginns.Derive("com.my-corp.cost-report", pluginns.PublisherOutside)
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}
	if n.ProtoPackage != "ext.com.my_corp.cost_report.v1" {
		t.Fatalf("ProtoPackage = %q", n.ProtoPackage)
	}
	if n.MCPToolPrefix != "ext_com_my_corp_cost_report_" {
		t.Fatalf("MCPToolPrefix = %q", n.MCPToolPrefix)
	}
	if n.RESTPrefix != "/api/v1/ext/com.my-corp.cost-report/" || n.Role != "ext.com.my-corp.cost-report" {
		t.Fatalf("REST/role keep the id: %+v", n)
	}
}

func TestDerive_RefusesCoreSecondLabel(t *testing.T) {
	for _, id := range []string{"quicbaas.services", "quicbaas.agents", "quicbaas.v1"} {
		_, err := pluginns.Derive(id, pluginns.PublisherOurs)
		var rn *pluginns.ReservedNameError
		if !errors.As(err, &rn) {
			t.Fatalf("Derive(%q) err = %v, want *ReservedNameError", id, err)
		}
		if rn.Surface != pluginns.SurfaceGRPC || !strings.Contains(err.Error(), id) {
			t.Fatalf("Derive(%q) err = %v, want the gRPC surface and the id named", id, err)
		}
	}
}

func TestDerive_RefusesProjectLabelOutside(t *testing.T) {
	_, err := pluginns.Derive("quicbaas.okta", pluginns.PublisherOutside)
	var rn *pluginns.ReservedNameError
	if !errors.As(err, &rn) || rn.Surface != pluginns.SurfacePluginID {
		t.Fatalf("err = %v, want *ReservedNameError on the plugin id", err)
	}
}

func TestDerive_RefusesMalformedID(t *testing.T) {
	cases := []struct {
		id  string
		pub pluginns.Publisher
	}{
		{"", pluginns.PublisherOutside},
		{"billing", pluginns.PublisherOutside},
		{"com.Example.billing", pluginns.PublisherOutside},
		{"com..billing", pluginns.PublisherOutside},
		{"com.-x.billing", pluginns.PublisherOutside},
		{"com.example_x.billing", pluginns.PublisherOutside},
		{"com.example.billing", pluginns.PublisherOurs}, // ours needs a project label
		{"com.example.billing", pluginns.Publisher(0)},
	}
	for _, c := range cases {
		_, err := pluginns.Derive(c.id, c.pub)
		var bad *pluginns.InvalidIDError
		if !errors.As(err, &bad) {
			t.Errorf("Derive(%q, %v) err = %v, want *InvalidIDError", c.id, c.pub, err)
		}
	}
}

// TestValidateID: an id has at least two labels, each a lower-case DNS label.
// Whose plugin it is does not count.
func TestValidateID(t *testing.T) {
	label63 := strings.Repeat("a", 63)
	for _, tc := range []struct {
		id    string
		valid bool
	}{
		{"quicbaas.okta", true},
		{"com.example.billing", true},
		{"com.my-corp.cost-report", true},
		{"com." + label63, true},
		{"", false},
		{"hello", false},
		{"Hello World", false},
		{"com.Example.billing", false},
		{"com..billing", false},
		{".billing", false},
		{"com.", false},
		{"com.-x.billing", false},
		{"com.x-.billing", false},
		{"com.example_x.billing", false},
		{"com." + label63 + "a", false},
	} {
		err := pluginns.ValidateID(tc.id)
		if tc.valid {
			if err != nil {
				t.Errorf("ValidateID(%q) = %v, want nil", tc.id, err)
			}
			continue
		}
		var bad *pluginns.InvalidIDError
		if !errors.As(err, &bad) || bad.ID != tc.id {
			t.Errorf("ValidateID(%q) = %v, want *InvalidIDError naming the id", tc.id, err)
		}
	}
}

func TestCheckCore_RefusesEachReservedSurface(t *testing.T) {
	cases := []struct {
		surface pluginns.Surface
		name    string
	}{
		{pluginns.SurfaceREST, "/api/v1/ext/billing"},
		{pluginns.SurfaceREST, "/api/v1/ext"},
		{pluginns.SurfaceREST, "/api/v1/{kind}/x"},
		{pluginns.SurfaceREST, "/api/v1/*"},
		{pluginns.SurfaceREST, "/api/v1/e{rest}/x"},
		{pluginns.SurfaceREST, "/api/v1/{a}t/x"},
		{pluginns.SurfaceREST, "/api/v1/e{mid}t"},
		{pluginns.SurfaceREST, "/api/v{n}/ext/x"},
		{pluginns.SurfaceREST, "/api/v1/e*"},
		{pluginns.SurfaceREST, "/api/v1*"},
		{pluginns.SurfaceREST, "/api/v1/{x:[^/]+}/y"},
		{pluginns.SurfaceREST, "/api/v1/{x:.+}z"},
		{pluginns.SurfaceREST, "/api/{x:.+}z"},
		{pluginns.SurfaceREST, "/api/v1/{a}-{b}"},
		{pluginns.SurfaceREST, "/api/v1/{x:[a-z]+}"},
		{pluginns.SurfaceREST, "/api/v1/{x:[a-z]+}/y"},
		{pluginns.SurfaceREST, "/api/v1/{x:e[a-z]t}/y"},
		{pluginns.SurfaceREST, "/api/v1/{a}{b}/y"},
		{pluginns.SurfaceREST, "/api/v1/{a}xt/y"},
		{pluginns.SurfaceREST, "/api/v1/{x:[a-z]{2}}t/y"},
		{pluginns.SurfaceREST, "/api/v1/ex*"},
		{pluginns.SurfaceREST, "/api/*"},
		{pluginns.SurfaceREST, "/*"},
		{pluginns.SurfaceREST, "/api/v1/%65xt/y"},
		{pluginns.SurfaceREST, "/api/v1%2Fext/y"},
		{pluginns.SurfaceREST, "/api%2fv1%2fext"},
		{pluginns.SurfaceREST, "/api/v1/ext%2Fy"},
		{pluginns.SurfaceREST, "/api/v1/%zz/y"},
		{pluginns.SurfaceREST, "/api//v1/ext/y"},
		{pluginns.SurfaceREST, "//api/v1/ext/y"},
		{pluginns.SurfaceREST, "/api/v1//ext/y"},
		{pluginns.SurfaceREST, "/api/v1/./ext/y"},
		{pluginns.SurfaceREST, "/api/v1/x/../ext/y"},
		{pluginns.SurfaceREST, "/api/v1/{x/y"},
		{pluginns.SurfaceREST, "/api/v1/{ext"},
		{pluginns.SurfaceREST, "/api/{v/ext/y"},
		{pluginns.SurfaceGRPC, "ext.billing.v1"},
		{pluginns.SurfaceMCP, "ext_billing_list"},
		{pluginns.SurfacePermission, "ext.billing:read"},
		{pluginns.SurfacePermission, "ext:read"},
		{pluginns.SurfaceRole, "ext.billing"},
		{pluginns.SurfaceStorage, "ext/billing/"},
		{pluginns.SurfaceDescriptor, "sys-web"},
		{pluginns.SurfaceDescriptor, "ext-web"},
		{pluginns.SurfaceModule, "ext.x"},
		{pluginns.SurfaceREST, ""},
	}
	for _, c := range cases {
		err := pluginns.CheckCore(c.surface, c.name, "go-quicbaas")
		var rn *pluginns.ReservedNameError
		if !errors.As(err, &rn) {
			t.Errorf("CheckCore(%s, %q) = %v, want *ReservedNameError", c.surface, c.name, err)
			continue
		}
		if rn.Surface != c.surface || rn.Owner != "go-quicbaas" || !strings.Contains(err.Error(), string(c.surface)) {
			t.Errorf("CheckCore(%s, %q) = %v: want surface and owner named", c.surface, c.name, err)
		}
	}
}

func TestCheckCore_AdmitsCoreNames(t *testing.T) {
	cases := []struct {
		surface pluginns.Surface
		name    string
	}{
		{pluginns.SurfaceREST, "/api/v1/extensions"},
		{pluginns.SurfaceREST, "/api/v1/agents/{id}"},
		{pluginns.SurfaceREST, "/v1/kv"},
		{pluginns.SurfaceREST, "/api/v1/a{rest}/x"},
		{pluginns.SurfaceREST, "/api/v1/e{rest}s/x"},
		{pluginns.SurfaceREST, "/api/v1/ext-{id}"},
		{pluginns.SurfaceREST, "/api/v1/{id}-x/y"},
		{pluginns.SurfaceREST, "/api/v1/extensions*"},
		{pluginns.SurfaceREST, "/api/v1/agents/e{rest}"},
		{pluginns.SurfaceREST, "/api/v1/nodes/{id:[0-9]+}/shards/{shard}"},
		{pluginns.SurfaceGRPC, "quicbaas.services.v1"},
		{pluginns.SurfaceGRPC, "extra.v1"},
		{pluginns.SurfaceMCP, "quicbaas_agent_list"},
		{pluginns.SurfaceMCP, "extract"},
		{pluginns.SurfacePermission, "agent:runtime:spawn"},
		{pluginns.SurfacePermission, "extensions:read"},
		{pluginns.SurfaceStorage, "__sys:services/"},
		{pluginns.SurfaceStorage, "extras/"},
		{pluginns.SurfaceDescriptor, "web"},
		{pluginns.SurfaceDescriptor, "system"},
	}
	for _, c := range cases {
		if err := pluginns.CheckCore(c.surface, c.name, "go-quicbaas"); err != nil {
			t.Errorf("CheckCore(%s, %q) = %v, want nil", c.surface, c.name, err)
		}
	}
}

func TestReservations_CarryTheRow(t *testing.T) {
	want := map[pluginns.Reservation]bool{
		{Surface: pluginns.SurfaceREST, Prefix: "/api/v1/ext/"}: true,
		{Surface: pluginns.SurfaceGRPC, Prefix: "ext."}:         true,
		{Surface: pluginns.SurfaceMCP, Prefix: "ext_"}:          true,
		{Surface: pluginns.SurfacePermission, Prefix: "ext."}:   true,
		{Surface: pluginns.SurfaceStorage, Prefix: "ext/"}:      true,
		{Surface: pluginns.SurfaceDescriptor, Prefix: "sys-"}:   true,
		{Surface: pluginns.SurfaceDescriptor, Prefix: "ext-"}:   true,
	}
	for _, r := range pluginns.Reservations() {
		delete(want, r)
	}
	if len(want) != 0 {
		t.Fatalf("reservations missing %v", want)
	}
}

func TestCheckDeclared(t *testing.T) {
	outside, err := pluginns.Derive("com.example.billing", pluginns.PublisherOutside)
	if err != nil {
		t.Fatal(err)
	}
	ours, err := pluginns.Derive("quicbaas.okta", pluginns.PublisherOurs)
	if err != nil {
		t.Fatal(err)
	}
	inside := pluginns.Declared{
		GRPCServices:    []string{"ext.com.example.billing.v1.Billing"},
		Routes:          []string{"/api/v1/ext/com.example.billing/invoices"},
		Tools:           []string{"ext_com_example_billing_invoice_list"},
		Permissions:     []string{"ext.com.example.billing.invoices:read"},
		StoragePrefixes: []string{"ext/com.example.billing/invoices/"},
	}
	if err := outside.CheckDeclared(inside); err != nil {
		t.Fatalf("inside names refused: %v", err)
	}
	if err := ours.CheckDeclared(pluginns.Declared{
		GRPCServices:    []string{"quicbaas.okta.v1.Okta"},
		Routes:          []string{"/api/v1/okta/sync"},
		Tools:           []string{"quicbaas_okta_sync"},
		Permissions:     []string{"ext.quicbaas.okta.sync:run"},
		StoragePrefixes: []string{"ext/quicbaas.okta/"},
	}); err != nil {
		t.Fatalf("ours inside refused: %v", err)
	}

	cases := []struct {
		name    string
		names   pluginns.Names
		decl    pluginns.Declared
		surface pluginns.Surface
		bad     string
	}{
		{"service of another package", outside, pluginns.Declared{GRPCServices: []string{"ext.com.example.other.v1.Billing"}}, pluginns.SurfaceGRPC, "ext.com.example.other.v1.Billing"},
		{"service in a sub-package", outside, pluginns.Declared{GRPCServices: []string{"ext.com.example.billing.v1.sub.Billing"}}, pluginns.SurfaceGRPC, "ext.com.example.billing.v1.sub.Billing"},
		{"core service", outside, pluginns.Declared{GRPCServices: []string{"quicbaas.services.v1.ServicesService"}}, pluginns.SurfaceGRPC, "quicbaas.services.v1.ServicesService"},
		{"route outside prefix", outside, pluginns.Declared{Routes: []string{"/api/v1/agents"}}, pluginns.SurfaceREST, "/api/v1/agents"},
		{"route of another plugin", outside, pluginns.Declared{Routes: []string{"/api/v1/ext/com.example.other/x"}}, pluginns.SurfaceREST, "/api/v1/ext/com.example.other/x"},
		{"ours route in ext", ours, pluginns.Declared{Routes: []string{"/api/v1/ext/quicbaas.okta/x"}}, pluginns.SurfaceREST, "/api/v1/ext/quicbaas.okta/x"},
		{"ours mixed route matching ext", ours, pluginns.Declared{Routes: []string{"/api/v1/e{rest}/x"}}, pluginns.SurfaceREST, "/api/v1/e{rest}/x"},
		{"tool outside prefix", outside, pluginns.Declared{Tools: []string{"quicbaas_agent_list"}}, pluginns.SurfaceMCP, "quicbaas_agent_list"},
		{"permission outside prefix", outside, pluginns.Declared{Permissions: []string{"secrets:read"}}, pluginns.SurfacePermission, "secrets:read"},
		{"permission with no action", outside, pluginns.Declared{Permissions: []string{"ext.com.example.billing.invoices"}}, pluginns.SurfacePermission, "ext.com.example.billing.invoices"},
		{"permission of another plugin", outside, pluginns.Declared{Permissions: []string{"ext.com.example.other.x:read"}}, pluginns.SurfacePermission, "ext.com.example.other.x:read"},
		{"storage outside prefix", outside, pluginns.Declared{StoragePrefixes: []string{"__sys:services/"}}, pluginns.SurfaceStorage, "__sys:services/"},
		{"storage of another plugin", ours, pluginns.Declared{StoragePrefixes: []string{"ext/com.example.billing/"}}, pluginns.SurfaceStorage, "ext/com.example.billing/"},
	}
	for _, c := range cases {
		err := c.names.CheckDeclared(c.decl)
		var on *pluginns.OutsideNamespaceError
		if !errors.As(err, &on) {
			t.Errorf("%s: err = %v, want *OutsideNamespaceError", c.name, err)
			continue
		}
		if on.Surface != c.surface || on.Name != c.bad || on.Plugin != c.names.ID {
			t.Errorf("%s: err = %+v, want surface %s name %q", c.name, on, c.surface, c.bad)
		}
	}
}

func TestCheckDeclared_RefusesUnderivedNames(t *testing.T) {
	err := pluginns.Names{}.CheckDeclared(pluginns.Declared{})
	var bad *pluginns.InvalidIDError
	if !errors.As(err, &bad) {
		t.Fatalf("err = %v, want *InvalidIDError", err)
	}
}

func TestIsReserved_DescriptorNamespaces(t *testing.T) {
	for ns, want := range map[string]bool{
		"sys-core": true, "ext-pkg": true, "": false, "default": false, "system": false, "extra": false,
	} {
		if got := pluginns.IsReserved(pluginns.SurfaceDescriptor, ns); got != want {
			t.Errorf("IsReserved(descriptor, %q) = %v, want %v", ns, got, want)
		}
	}
}
