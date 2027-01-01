package rest

import (
	"encoding/base64"
	"testing"
)

// TestMapServerPolicyListToSDK_CarriesSpecYAML: the server's spec_yaml reaches
// the SDK's Policy.SpecYAML; an answer without it leaves the field empty.
func TestMapServerPolicyListToSDK_CarriesSpecYAML(t *testing.T) {
	const document = "apiVersion: iam.quicbaas.io/v1\nkind: Policy\n"
	policies := decodeSDKPolicyList(t, `{"policies":[
		{"apiVersion":"iam.quicbaas.io/v1","metadata":{"name":"p1"},"spec":{},
		 "spec_yaml":"`+base64.StdEncoding.EncodeToString([]byte(document))+`"},
		{"apiVersion":"iam.quicbaas.io/v1","metadata":{"name":"p2"},"spec":{}}]}`)
	if len(policies) != 2 {
		t.Fatalf("got %d policies, want 2", len(policies))
	}
	if got := string(policies[0].SpecYAML); got != document {
		t.Errorf("SpecYAML = %q, want %q", got, document)
	}
	if len(policies[1].SpecYAML) != 0 {
		t.Errorf("SpecYAML = %q, want none", policies[1].SpecYAML)
	}
}
