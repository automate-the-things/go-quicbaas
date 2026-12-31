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

package config

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// loadKMSFile writes content as a configuration file and returns the KMS
// section the Loader reads from it.
func loadKMSFile(t *testing.T, content []byte) KMSConfig {
	t.Helper()
	path := filepath.Join(t.TempDir(), "quicbaas.yaml")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("write configuration: %v", err)
	}
	cfg, err := NewLoader().Load(path)
	if err != nil {
		t.Fatalf("Load() = %v", err)
	}
	return cfg.KMS
}

// TestKMSConfig_FileSetsEveryKey loads a file that sets every key of the kms:
// section by its literal name and compares the whole section, so a renamed key
// fails here.
func TestKMSConfig_FileSetsEveryKey(t *testing.T) {
	const file = `
kms:
  enabled: false
  backend: tpm2
  enabled_backends: [software, tpm2]
  raft:
    shard_id: 11
    replica_count: 12
    quorum: 13
    election_timeout: 14s
    heartbeat_interval: 15ms
  defaults:
    algorithm: AES-128-GCM
    rotation_period: 720h
  safety:
    usage_warning: 61
    auto_rotate: 62
    check_interval: 63m
  cache:
    enabled: false
    ttl: 64s
    max_keys: 65
  software:
    key_dir: /keys
    key_perms: 0400
    encryption: ChaCha20-Poly1305
  tpm2:
    device: /dev/tpm9
    pcr_banks: [1, 3]
    owner_auth: owner-value
    srk_handle: 0x81000009
  pkcs11:
    library: /lib/p11.so
    token_label: token
    slot_id: 7
    pin: pin-value
    key_label_prefix: prefix-
  aws_kms:
    region: us-east-1
    key_id: aws-key
    role_arn: aws-role
    endpoint: https://aws.example.com
  azure_kv:
    vault_url: https://vault.example.com
    key_name: azure-key
    key_version: azure-version
    client_id: azure-client
  gcp_kms:
    project_id: project
    location: global
    key_ring: ring
    crypto_key: gcp-key
    key_version: 8
  avr:
    device: /dev/ttyUSB9
    baud: 9600
    key_cn: identity
    request_timeout: 16s
`
	want := KMSConfig{
		Backend:         BackendTypeTPM2,
		EnabledBackends: []BackendType{BackendTypeSoftware, BackendTypeTPM2},
		Raft: KMSRaftConfig{
			ShardID: 11, ReplicaCount: 12, Quorum: 13,
			ElectionTimeout: 14 * time.Second, HeartbeatInterval: 15 * time.Millisecond,
		},
		Defaults: KMSDefaultsConfig{Algorithm: "AES-128-GCM", RotationPeriod: 720 * time.Hour},
		Safety:   KMSSafetyConfig{UsageWarning: 61, AutoRotate: 62, CheckInterval: 63 * time.Minute},
		Cache:    KMSCacheConfig{TTL: 64 * time.Second, MaxKeys: 65},
		Software: SoftwareBackendConfig{KeyDir: "/keys", KeyPerms: 0o400, Encryption: "ChaCha20-Poly1305"},
		TPM2: TPM2BackendConfig{
			Device: "/dev/tpm9", PCRBanks: []int{1, 3}, OwnerAuth: "owner-value", SRKHandle: 0x81000009,
		},
		PKCS11: PKCS11BackendConfig{
			Library: "/lib/p11.so", TokenLabel: "token", SlotID: 7, PIN: "pin-value", KeyLabelPrefix: "prefix-",
		},
		AWSKMS: AWSKMSBackendConfig{
			Region: "us-east-1", KeyID: "aws-key", RoleARN: "aws-role", Endpoint: "https://aws.example.com",
		},
		AzureKV: AzureKVBackendConfig{
			VaultURL: "https://vault.example.com", KeyName: "azure-key",
			KeyVersion: "azure-version", ClientID: "azure-client",
		},
		GCPKMS: GCPKMSBackendConfig{
			ProjectID: "project", Location: "global", KeyRing: "ring", CryptoKey: "gcp-key", KeyVersion: 8,
		},
		AVR: AVRBackendConfig{
			Device: "/dev/ttyUSB9", Baud: 9600, KeyCN: "identity", RequestTimeout: 16 * time.Second,
		},
	}
	if got := loadKMSFile(t, []byte(file)); !reflect.DeepEqual(got, want) {
		t.Errorf("kms section read from the file:\n got %+v\nwant %+v", got, want)
	}
}

// kmsKey is one setting of the kms: section: its documented key, its path in
// KMSConfig and the value the file gives it.
type kmsKey struct {
	name  string
	index []int
	want  any
}

// fillKMSKeys gives every setting of typ, whose shipped values are defaults, a
// value that differs from the shipped one. It returns the block as a file
// holds it, under the documented (yaml) names, and appends each setting to
// keys.
func fillKMSKeys(t *testing.T, typ reflect.Type, defaults reflect.Value, prefix string, index []int, keys *[]kmsKey) map[string]any {
	t.Helper()
	block := make(map[string]any, typ.NumField())
	for i := range typ.NumField() {
		field := typ.Field(i)
		name, _, _ := strings.Cut(field.Tag.Get("yaml"), ",")
		if name == "" || name == "-" {
			t.Errorf("field %s.%s documents no key", typ.Name(), field.Name)
			continue
		}
		path := append(append([]int(nil), index...), i)
		key := prefix + "." + name
		if field.Type.Kind() == reflect.Struct {
			block[name] = fillKMSKeys(t, field.Type, defaults.Field(i), key, path, keys)
			continue
		}

		n := 1000 + len(*keys)
		value := reflect.New(field.Type).Elem()
		var inFile any
		switch {
		case field.Type == reflect.TypeFor[time.Duration]():
			value.SetInt(int64(time.Duration(n) * time.Second))
			inFile = fmt.Sprintf("%ds", n)
		case value.Kind() == reflect.Bool:
			value.SetBool(!defaults.Field(i).Bool())
			inFile = value.Bool()
		case value.CanInt():
			value.SetInt(int64(n))
			inFile = n
		case value.CanUint():
			value.SetUint(uint64(n))
			inFile = n
		case value.Kind() == reflect.String:
			value.SetString(key)
			inFile = key
		case value.Kind() == reflect.Slice && field.Type.Elem().Kind() == reflect.String:
			value.Set(reflect.MakeSlice(field.Type, 1, 1))
			value.Index(0).SetString(key)
			inFile = []string{key}
		case value.Kind() == reflect.Slice && field.Type.Elem().Kind() == reflect.Int:
			value.Set(reflect.MakeSlice(field.Type, 1, 1))
			value.Index(0).SetInt(int64(n))
			inFile = []int{n}
		default:
			t.Errorf("%s has type %s, which this test cannot set; extend it", key, field.Type)
			continue
		}
		block[name] = inFile
		*keys = append(*keys, kmsKey{name: key, index: path, want: value.Interface()})
	}
	return block
}

// TestKMSConfig_EveryFieldIsReadUnderItsDocumentedName walks KMSConfig by
// reflection, so a field added without the tag the decoder reads fails here by
// name.
func TestKMSConfig_EveryFieldIsReadUnderItsDocumentedName(t *testing.T) {
	var keys []kmsKey
	section := fillKMSKeys(t, reflect.TypeFor[KMSConfig](), reflect.ValueOf(Default().KMS), "kms", nil, &keys)
	file, err := yaml.Marshal(map[string]any{"kms": section})
	if err != nil {
		t.Fatalf("marshal configuration: %v", err)
	}

	got := reflect.ValueOf(loadKMSFile(t, file))
	for _, key := range keys {
		if value := got.FieldByIndex(key.index).Interface(); !reflect.DeepEqual(value, key.want) {
			t.Errorf("%s: read %v, the file sets %v", key.name, value, key.want)
		}
	}
}
