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

package transparency

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

var (
	payloadDigest = "sha256:" + strings.Repeat("12", 32)
	imageDigest   = "sha256:" + strings.Repeat("ab", 32)
)

// sample is one record of each event.
func sample() map[Event]Record {
	return map[Event]Record{
		EventAdmission: Admission{
			Kind: KindRelease, Service: "web", Version: "2.0.0", Digest: payloadDigest, KeyID: "release-key",
			Decision: DecisionRefused, Reason: "class-not-allowed",
		},
		EventDeployment: Deployment{
			Kind: KindRelease, Service: "web", Generation: "gen-1", Epoch: 7, From: "a", To: "b",
			Version: "2.0.0", Digest: payloadDigest, Image: imageDigest, KeyID: "release-key",
		},
		EventSlotSwitch: SlotSwitch{
			Service: "web", Generation: "gen-1", Epoch: 7, From: "a", To: "b",
			Version: "2.0.0", Image: imageDigest, KeyID: "release-key",
		},
		EventPolicyChange: PolicyChange{
			Kind: "admission", Name: "default", Version: 3, Digest: payloadDigest, KeyID: "policy-key",
		},
		EventClusterManifest: ClusterManifest{
			Cluster: "east", Version: 4, Digest: payloadDigest, KeyID: "manifest-key",
		},
	}
}

// TestRecord_GoldenBytes pins the bytes and the digest of each event's
// record: a log holds the digest for ever, so the bytes may not change.
func TestRecord_GoldenBytes(t *testing.T) {
	golden := map[Event]struct{ data, digest string }{
		EventAdmission: {
			data: `{"event":"admission","tenant":"acme","record":{"kind":"release","service":"web","version":"2.0.0",` +
				`"digest":"` + payloadDigest + `","key_id":"release-key","decision":"refused","reason":"class-not-allowed"}}`,
			digest: "sha256:686f4061c1b02c9d9af868bac4644fa432a4f20e67af179cedc00bf58776d3b6",
		},
		EventDeployment: {
			data: `{"event":"deployment","tenant":"acme","record":{"kind":"release","service":"web","generation":"gen-1","epoch":7,` +
				`"from":"a","to":"b","version":"2.0.0","digest":"` + payloadDigest + `","image":"` + imageDigest + `","key_id":"release-key"}}`,
			digest: "sha256:a7c0fea91c3c9496f33c4ccc44a19bf87f6162698c0d32c5220517d60eb0b275",
		},
		EventSlotSwitch: {
			data: `{"event":"slot-switch","tenant":"acme","record":{"service":"web","generation":"gen-1","epoch":7,` +
				`"from":"a","to":"b","version":"2.0.0","image":"` + imageDigest + `","key_id":"release-key"}}`,
			digest: "sha256:52aa06e557b2b169c29f52b3a427f5334dfd51c6ff1e0a800105214e995fb29a",
		},
		EventPolicyChange: {
			data: `{"event":"policy-change","tenant":"acme","record":{"kind":"admission","name":"default","version":3,` +
				`"digest":"` + payloadDigest + `","key_id":"policy-key"}}`,
			digest: "sha256:c1c7012fe9f34ae4184e066d9a6be500cf77419ae4d1ed51bd812e90e7694276",
		},
		EventClusterManifest: {
			data: `{"event":"cluster-manifest","tenant":"acme","record":{"cluster":"east","version":4,` +
				`"digest":"` + payloadDigest + `","key_id":"manifest-key"}}`,
			digest: "sha256:efac5be40e78018478cbbedd533d6fc452cb2ca55df036e0728408c120005d10",
		},
	}
	records := sample()
	if len(records) != len(golden) {
		t.Fatalf("%d sample records, %d golden ones", len(records), len(golden))
	}
	for event, want := range golden {
		t.Run(string(event), func(t *testing.T) {
			data, digest, err := Encode("acme", event, records[event])
			if err != nil {
				t.Fatal(err)
			}
			if string(data) != want.data {
				t.Errorf("bytes = %s\n want %s", data, want.data)
			}
			if digest != want.digest {
				t.Errorf("digest = %s, want %s", digest, want.digest)
			}
		})
	}
}

// TestRecord_HoldsNoContent pins what a record can hold: names, versions,
// digests, a key's identifier and a decision. A new field, or one of a type
// that takes a document, fails here first.
func TestRecord_HoldsNoContent(t *testing.T) {
	allowed := map[string]bool{
		"Kind": true, "Service": true, "Name": true, "Cluster": true,
		"Version": true, "Generation": true, "Epoch": true, "From": true, "To": true,
		"Digest": true, "Image": true, "KeyID": true, "Decision": true, "Reason": true,
	}
	for event, record := range sample() {
		typ := reflect.TypeOf(record)
		for i := range typ.NumField() {
			f := typ.Field(i)
			if !allowed[f.Name] {
				t.Errorf("%s: field %s is not one a record may have", event, f.Name)
			}
			if k := f.Type.Kind(); k != reflect.String && k != reflect.Uint64 {
				t.Errorf("%s: field %s is a %s, which can hold a document", event, f.Name, k)
			}
		}
	}

	const content = "LOG_LEVEL=debug, from the manifest"
	refused := map[string]Record{
		"reason":                  Admission{Kind: KindManifest, Service: "web", Digest: payloadDigest, KeyID: "k", Decision: DecisionRefused, Reason: content},
		"decision":                Admission{Kind: KindManifest, Service: "web", Digest: payloadDigest, KeyID: "k", Decision: content},
		"admission digest":        Admission{Kind: KindManifest, Service: "web", Digest: content, KeyID: "k", Decision: DecisionAdmitted},
		"admission kind":          Admission{Kind: content, Service: "web", Digest: payloadDigest, KeyID: "k", Decision: DecisionAdmitted},
		"deployment digest":       Deployment{Kind: KindManifest, Service: "web", Digest: content, Image: imageDigest},
		"deployment image":        Deployment{Kind: KindManifest, Service: "web", Image: content},
		"slot-switch image":       SlotSwitch{Service: "web", To: "b", Version: "1", Image: content},
		"policy-change digest":    PolicyChange{Kind: "admission", Name: "default", Version: 1, Digest: content, KeyID: "k"},
		"cluster-manifest digest": ClusterManifest{Version: 1, Digest: content},
	}
	for name, record := range refused {
		data, _, err := Encode("acme", record.Event(), record)
		if !errors.Is(err, ErrRecord) || data != nil {
			t.Errorf("%s: encode = %s, %v, want ErrRecord", name, data, err)
			continue
		}
		if strings.Contains(err.Error(), content) {
			t.Errorf("%s: the refusal quotes the content: %v", name, err)
		}
	}
}

func TestEncode_RefusesAnIncompleteRecord(t *testing.T) {
	job := Admission{Kind: KindJob, Service: "etl", Digest: payloadDigest, KeyID: "k"}
	refusedWithoutReason, admittedWithReason := job, job
	refusedWithoutReason.Decision = DecisionRefused
	admittedWithReason.Decision, admittedWithReason.Reason = DecisionAdmitted, "why"
	for name, tc := range map[string]struct {
		tenant string
		event  Event
		record Record
	}{
		"no record":              {"acme", EventDeployment, nil},
		"no tenant":              {"", EventSlotSwitch, sample()[EventSlotSwitch]},
		"another event":          {"acme", EventAdmission, sample()[EventDeployment]},
		"unknown event":          {"acme", "slot_switch", sample()[EventSlotSwitch]},
		"empty admission":        {"acme", EventAdmission, Admission{}},
		"empty deployment":       {"acme", EventDeployment, Deployment{}},
		"empty slot switch":      {"acme", EventSlotSwitch, SlotSwitch{}},
		"empty policy change":    {"acme", EventPolicyChange, PolicyChange{}},
		"empty cluster manifest": {"acme", EventClusterManifest, ClusterManifest{}},
		"refused, no reason":     {"acme", EventAdmission, refusedWithoutReason},
		"admitted, a reason":     {"acme", EventAdmission, admittedWithReason},
	} {
		if data, digest, err := Encode(tc.tenant, tc.event, tc.record); !errors.Is(err, ErrRecord) || data != nil || digest != "" {
			t.Errorf("%s: encode = %s, %q, %v, want ErrRecord", name, data, digest, err)
		}
	}
}

// TestEncode_TheDigestIsOfTheBytes pins that a reader who has the bytes
// recomputes the digest the log holds, and that the tenant is part of it.
func TestEncode_TheDigestIsOfTheBytes(t *testing.T) {
	for event, record := range sample() {
		data, digest, err := Encode("acme", event, record)
		if err != nil {
			t.Fatal(err)
		}
		if !json.Valid(data) || DigestOf(data) != digest {
			t.Errorf("%s: the digest of %s is not %s", event, data, digest)
		}
		if _, other, err := Encode("globex", event, record); err != nil || other == digest {
			t.Errorf("%s: another tenant's record has the same digest (%v)", event, err)
		}
	}
}
