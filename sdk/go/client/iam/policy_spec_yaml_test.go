package iam

import (
	"encoding/base64"
	"testing"
)

// TestConvertToPolicy_SpecYAML: the policy document of a map response reaches
// Policy.SpecYAML from its JSON (base64) and its byte form.
func TestConvertToPolicy_SpecYAML(t *testing.T) {
	const document = "apiVersion: iam.quicbaas.io/v1\nkind: Policy\n"
	tests := []struct {
		name  string
		value interface{}
		want  string
	}{
		{"base64", base64.StdEncoding.EncodeToString([]byte(document)), document},
		{"bytes", []byte(document), document},
		{"not base64", "kind: Policy", ""},
		{"absent", nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			policy, ok := convertToPolicy(map[string]interface{}{"name": "p1", "spec_yaml": tt.value})
			if !ok {
				t.Fatal("convertToPolicy refused the map")
			}
			if got := string(policy.SpecYAML); got != tt.want {
				t.Errorf("SpecYAML = %q, want %q", got, tt.want)
			}
		})
	}
}
