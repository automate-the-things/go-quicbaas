package service

import (
	"errors"
	"testing"
)

// An issued fleet node certificate whose subject OU is missing or names
// another tenant is refused before deploy installs it; enrollment would
// reject it.
func TestCheckFleetNodeCertIdentity_RequiresTheTenantOU(t *testing.T) {
	san := "spiffe://quicbaas.test/tenant/" + sdkIssuerTenant + "/svc/agent-1"
	for _, tc := range []struct {
		name   string
		ou     []string
		wantOK bool
	}{
		{name: "no OU", ou: nil},
		{name: "another tenant's OU", ou: []string{"other"}},
		{name: "legacy agents OU", ou: []string{"agents"}},
		{name: "the tenant's OU", ou: []string{sdkIssuerTenant}, wantOK: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			leaf := selfSignedSPIFFELeaf(t, san)
			leaf.Subject.OrganizationalUnit = tc.ou
			err := CheckFleetNodeCertIdentity(leaf, sdkIssuerTenant)
			if tc.wantOK {
				if err != nil {
					t.Fatalf("CheckFleetNodeCertIdentity: %v", err)
				}
				return
			}
			var ouErr *FleetNodeCertOUError
			if !errors.As(err, &ouErr) {
				t.Fatalf("err = %v; want *FleetNodeCertOUError", err)
			}
		})
	}
}
