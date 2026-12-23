// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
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

// Package credstore generates dynamic secrets into go-qrdb's barrier-backed
// credential store, where `credential://` references resolve them.
package credstore

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	qrdbsdk "github.com/jeremyhahn/go-qrdb/sdk/go"

	"github.com/jeremyhahn/go-quicbaas/pkg/credentials"
)

// GeneratorType is the role generator_type of this generator.
const GeneratorType = "credential"

// Config keys, defaults and bounds.
const (
	configLength   = "length"
	configEncoding = "encoding"

	encodingBase64 = "base64"
	encodingHex    = "hex"

	defaultLength = 32
	minLength     = 16
	maxLength     = 1024

	idBytes         = 16
	referencePrefix = "dynamic-"
	referenceScheme = "credential://"
)

// Store is the credential store one call writes to: the caller's tenant's
// barrier-backed store, or the system store for a call with no tenant.
type Store interface {
	Put(ctx context.Context, name string, value []byte) error
	Delete(ctx context.Context, name string) error
}

// Retriever is a Store that reads a stored value back. Revoke needs it to
// delete a credential that names its minted value only while the store
// still holds that value.
type Retriever interface {
	Retrieve(ctx context.Context, name string) ([]byte, error)
}

// VersionReader is a Store that reads a credential's retained versions.
// Revoke needs it when the current value is not the minted one: a rotation's
// grace period can keep the minted value readable by version number.
type VersionReader interface {
	ListVersions(ctx context.Context, name string) ([]qrdbsdk.CredentialVersion, error)
	RetrieveVersion(ctx context.Context, name string, version uint64) ([]byte, error)
}

// ErrMintedVersionRetained is Revoke's answer while a retained historical
// version still holds the minted value: the teardown keeps the lease binding
// and retries, so the value is never readable without its lease.
var ErrMintedVersionRetained = errors.New("credstore: the minted value is still readable as a retained version")

// StoreFor returns the Store for ctx's tenant. It fails closed: a tenant
// with no unsealed barrier is an error, never the system store.
type StoreFor func(ctx context.Context) (Store, error)

// ReferenceName is the credential-store name of a generated credential:
// "dynamic-" + credentialID. A caller resolves it as credential://<name>.
func ReferenceName(credentialID string) string {
	return referencePrefix + credentialID
}

// ParseReferenceName returns the credential ID of a name ReferenceName could
// have produced for an ID this generator or the dynamic-secrets service
// mints: "dynamic-" followed by idBytes of lower-case hex. Any other name,
// such as a static credential stored as "dynamic-config", is not a generated
// credential's name and reports false.
func ParseReferenceName(name string) (string, bool) {
	id, ok := strings.CutPrefix(name, referencePrefix)
	if !ok || len(id) != 2*idBytes {
		return "", false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return "", false
		}
	}
	return id, true
}

// Generator mints random secrets into the credential store. It holds no
// logger, and nothing it returns carries a secret value except the generated
// credential's Data.
type Generator struct {
	storeFor StoreFor
	now      func() time.Time
}

var (
	_ credentials.CredentialGenerator = (*Generator)(nil)
	_ credentials.MaterialKeeper      = (*Generator)(nil)
)

// NewGenerator returns the generator. A nil storeFor is an error.
func NewGenerator(storeFor StoreFor) (*Generator, error) {
	if storeFor == nil {
		return nil, errors.New("credstore: nil store resolver")
	}
	return &Generator{storeFor: storeFor, now: time.Now}, nil
}

// Type returns GeneratorType.
func (g *Generator) Type() string { return GeneratorType }

// KeepsMaterial reports true: the secret lives in the credential store only.
func (g *Generator) KeepsMaterial() bool { return true }

type genConfig struct {
	length   int
	encoding string
}

func parseConfig(config map[string]string) (genConfig, error) {
	cfg := genConfig{length: defaultLength, encoding: encodingBase64}
	for key, raw := range config {
		switch key {
		case configLength:
			n, err := strconv.Atoi(raw)
			if err != nil {
				return cfg, fmt.Errorf("credstore: config %q must be a decimal number of bytes", configLength)
			}
			if n < minLength || n > maxLength {
				return cfg, fmt.Errorf("credstore: config %q must be between %d and %d", configLength, minLength, maxLength)
			}
			cfg.length = n
		case configEncoding:
			if raw != encodingBase64 && raw != encodingHex {
				return cfg, fmt.Errorf("credstore: config %q must be %q or %q", configEncoding, encodingBase64, encodingHex)
			}
			cfg.encoding = raw
		default:
			return cfg, fmt.Errorf("credstore: unknown config key %q", key)
		}
	}
	return cfg, nil
}

// ValidateConfig accepts only the keys "length" (16 to 1024 bytes, default
// 32) and "encoding" ("base64" or "hex", default "base64").
func (g *Generator) ValidateConfig(config map[string]string) error {
	_, err := parseConfig(config)
	return err
}

// Generate mints a random secret, writes it to the caller's credential store
// under ReferenceName(id), and returns it with its credential:// reference.
func (g *Generator) Generate(ctx context.Context, role *credentials.Role) (*credentials.Credential, error) {
	if role == nil {
		return nil, errors.New("credstore: generate: nil role")
	}
	cfg, err := parseConfig(role.Config)
	if err != nil {
		return nil, err
	}

	id, reserved := credentials.ReservedCredentialID(ctx)
	if !reserved {
		idRaw := make([]byte, idBytes)
		if _, err := rand.Read(idRaw); err != nil {
			return nil, fmt.Errorf("credstore: generate: credential id: %w", err)
		}
		id = hex.EncodeToString(idRaw)
	}

	secret := make([]byte, cfg.length)
	if _, err := rand.Read(secret); err != nil {
		return nil, fmt.Errorf("credstore: generate %s: random value: %w", id, err)
	}
	var value string
	if cfg.encoding == encodingHex {
		value = hex.EncodeToString(secret)
	} else {
		value = base64.RawURLEncoding.EncodeToString(secret)
	}
	clear(secret)

	store, err := g.storeFor(ctx)
	if err != nil {
		return nil, fmt.Errorf("credstore: generate %s: credential store: %w", id, err)
	}
	// Nothing is minted into a store whose teardown could not finish:
	// Revoke reads the value back, and reads retained versions once the
	// current value is no longer the minted one.
	if err := tearsDown(store); err != nil {
		return nil, fmt.Errorf("credstore: generate %s: %w", id, err)
	}
	if err := store.Put(ctx, ReferenceName(id), []byte(value)); err != nil {
		return nil, fmt.Errorf("credstore: generate %s: store: %w", id, err)
	}

	now := g.now()
	return &credentials.Credential{
		CredentialID: id,
		Type:         GeneratorType,
		Data: map[string]string{
			"value":                   value,
			"reference":               referenceScheme + ReferenceName(id),
			credentials.MaterialIDKey: materialID([]byte(value)),
		},
		CreatedAt: now,
		ExpiresAt: now.Add(role.DefaultTTL),
	}, nil
}

// materialID is the non-secret identifier of a minted value: the hex SHA-256
// of the value. The value is at least 16 random bytes, so the digest does not
// reveal it.
func materialID(value []byte) string {
	sum := sha256.Sum256(value)
	return hex.EncodeToString(sum[:])
}

// mintedVersionRetained returns ErrMintedVersionRetained when a retained
// non-current version of credential id still holds the minted value, nil
// when none does. A store that cannot read versions, or a version read that
// fails, is an error: the revoke cannot show the value is gone.
func mintedVersionRetained(ctx context.Context, store Store, id string, isMinted func([]byte) bool) error {
	versions, ok := store.(VersionReader)
	if !ok {
		return fmt.Errorf("credstore: revoke %s: the credential store cannot read retained versions", id)
	}
	name := ReferenceName(id)
	list, err := versions.ListVersions(ctx, name)
	if err != nil {
		if errors.Is(err, qrdbsdk.ErrCredentialNotFound) {
			return nil
		}
		return fmt.Errorf("credstore: revoke %s: list versions: %w", id, err)
	}
	for _, v := range list {
		if v.IsCurrent {
			continue
		}
		held, err := versions.RetrieveVersion(ctx, name, v.Version)
		if err != nil {
			// A version whose grace period has elapsed is denied to every
			// reader, as one that is gone.
			if errors.Is(err, qrdbsdk.ErrCredentialNotFound) || errors.Is(err, qrdbsdk.ErrVersionNotFound) ||
				errors.Is(err, qrdbsdk.ErrVersionExpired) {
				continue
			}
			return fmt.Errorf("credstore: revoke %s: read version %d: %w", id, v.Version, err)
		}
		retained := isMinted(held)
		clear(held)
		if retained {
			return fmt.Errorf("credstore: revoke %s: version %d: %w", id, v.Version, ErrMintedVersionRetained)
		}
	}
	return nil
}

// ErrStoreCannotTearDown is Generate's refusal of a credential store that
// Revoke could not finish a teardown over: one that cannot read a value
// back, or cannot read retained versions.
var ErrStoreCannotTearDown = errors.New("credstore: the credential store cannot tear down what it mints")

// tearsDown refuses a store Revoke could not finish a teardown over.
func tearsDown(store Store) error {
	if _, ok := store.(Retriever); !ok {
		return fmt.Errorf("%w: it cannot read a value back", ErrStoreCannotTearDown)
	}
	if _, ok := store.(VersionReader); !ok {
		return fmt.Errorf("%w: it cannot read retained versions", ErrStoreCannotTearDown)
	}
	return nil
}

// Revoke deletes the credential from the caller's credential store. A
// credential that is already gone is success, so the revoke is idempotent.
func (g *Generator) Revoke(ctx context.Context, cred *credentials.Credential) error {
	if cred == nil || cred.CredentialID == "" {
		return errors.New("credstore: revoke: empty credential id")
	}
	id := cred.CredentialID
	store, err := g.storeFor(ctx)
	if err != nil {
		return fmt.Errorf("credstore: revoke %s: credential store: %w", id, err)
	}
	// A credential that names the value it minted, or the material ID of
	// that value (the stored record keeps only the ID), is deleted only while
	// the store still holds that value: a name a caller reused after this
	// credential was destroyed holds a different value, and is left alone.
	// So a retried teardown whose first pass deleted the value but not the
	// record never deletes a replacement.
	minted, mintedID := cred.Data["value"], cred.Data[credentials.MaterialIDKey]
	if minted != "" || mintedID != "" {
		reader, ok := store.(Retriever)
		if !ok {
			return fmt.Errorf("credstore: revoke %s: the credential store cannot read back the minted value", id)
		}
		held, err := reader.Retrieve(ctx, ReferenceName(id))
		if err != nil {
			if errors.Is(err, qrdbsdk.ErrCredentialNotFound) {
				return nil
			}
			return fmt.Errorf("credstore: revoke %s: read back: %w", id, err)
		}
		isMinted := func(v []byte) bool {
			if minted != "" {
				return subtle.ConstantTimeCompare(v, []byte(minted)) == 1
			}
			return subtle.ConstantTimeCompare([]byte(materialID(v)), []byte(mintedID)) == 1
		}
		same := isMinted(held)
		clear(held)
		if !same {
			// The current value is not the minted one, so it is left alone.
			// The minted value may still be readable as a retained version
			// (a rotation with a grace period): the revoke then fails, and
			// the teardown keeps the credential record, so the version stays
			// bound to its expired lease until it is inaccessible.
			return mintedVersionRetained(ctx, store, id, isMinted)
		}
	}
	if err := store.Delete(ctx, ReferenceName(id)); err != nil {
		if errors.Is(err, qrdbsdk.ErrCredentialNotFound) {
			return nil
		}
		return fmt.Errorf("credstore: revoke %s: delete: %w", id, err)
	}
	return nil
}

// Rotate generates a new credential, then revokes the old one. If the revoke
// fails, the new credential is returned together with the error, so the
// caller keeps it and sees the failure.
func (g *Generator) Rotate(ctx context.Context, old *credentials.Credential, role *credentials.Role) (*credentials.Credential, error) {
	next, err := g.Generate(ctx, role)
	if err != nil {
		return nil, err
	}
	if old != nil {
		if err := g.Revoke(ctx, old); err != nil {
			return next, fmt.Errorf("credstore: rotate %s: revoke previous: %w", next.CredentialID, err)
		}
	}
	return next, nil
}
