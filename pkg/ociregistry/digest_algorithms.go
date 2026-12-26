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

package ociregistry

import (
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"hash"
	"sort"
	"strconv"
	"strings"
)

// DefaultDigestAlgorithm is the algorithm the registry addresses content
// by when the client names none: a manifest put by tag, and an image
// written by Push, are stored under the SHA-256 of their bytes.
const DefaultDigestAlgorithm = "sha256"

// digestAlgorithm is one content-address algorithm the distribution API
// accepts: its hash and the length of its lowercase hex encoding.
type digestAlgorithm struct {
	newHash func() hash.Hash
	hexLen  int
}

// digestAlgorithms are the algorithms a content address may name. The
// algorithm of a digest is the identifier the digest string carries
// ("<algorithm>:<hex>"), as the cryptographic agility contract asks: it
// is never inferred, and an identifier outside this set is refused
// rather than read as the default. These are the algorithms the OCI
// image specification registers.
var digestAlgorithms = map[string]digestAlgorithm{
	"sha256": {newHash: sha256.New, hexLen: sha256.Size * 2},
	"sha512": {newHash: sha512.New, hexLen: sha512.Size * 2},
}

// DigestAlgorithms returns the identifiers of the digest algorithms the
// registry accepts, sorted.
func DigestAlgorithms() []string {
	out := make([]string, 0, len(digestAlgorithms))
	for name := range digestAlgorithms {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// ParseDigest splits digest into its algorithm identifier and its hex
// encoding. It refuses a digest with no identifier, an identifier the
// registry does not accept, or an encoding that is not the algorithm's
// length in lowercase hex.
func ParseDigest(digest string) (algorithm, encoded string, err error) {
	algorithm, encoded, ok := strings.Cut(digest, ":")
	if !ok || algorithm == "" {
		return "", "", InvalidDigestError{Digest: digest, Reason: "missing algorithm identifier"}
	}
	alg, ok := digestAlgorithms[algorithm]
	if !ok {
		return "", "", InvalidDigestError{Digest: digest, Reason: "unsupported digest algorithm " + algorithm + "; accepted: " + strings.Join(DigestAlgorithms(), ", ")}
	}
	if len(encoded) != alg.hexLen || !isLowerHex(encoded) {
		return "", "", InvalidDigestError{Digest: digest, Reason: "a " + algorithm + " digest is " + strconv.Itoa(alg.hexLen) + " lowercase hex characters"}
	}
	return algorithm, encoded, nil
}

// IsDigest reports whether s is a digest the registry accepts.
func IsDigest(s string) bool {
	_, _, err := ParseDigest(s)
	return err == nil
}

// NewDigestHash returns a hash for the named algorithm, for a caller that
// digests content as it streams.
func NewDigestHash(algorithm string) (hash.Hash, error) {
	alg, ok := digestAlgorithms[algorithm]
	if !ok {
		return nil, InvalidDigestError{Digest: algorithm + ":", Reason: "unsupported digest algorithm " + algorithm + "; accepted: " + strings.Join(DigestAlgorithms(), ", ")}
	}
	return alg.newHash(), nil
}

// ComputeDigest returns the digest of content under the named algorithm,
// as "<algorithm>:<hex>".
func ComputeDigest(algorithm string, content []byte) (string, error) {
	h, err := NewDigestHash(algorithm)
	if err != nil {
		return "", err
	}
	h.Write(content)
	return algorithm + ":" + hex.EncodeToString(h.Sum(nil)), nil
}

// digestAs returns the digest of content under the algorithm reference
// names when reference is an accepted digest, else under the default
// algorithm: a manifest put by digest is addressed by that digest's
// algorithm, and one put by tag by SHA-256.
func digestAs(reference string, content []byte) string {
	algorithm := DefaultDigestAlgorithm
	if a, _, err := ParseDigest(reference); err == nil {
		algorithm = a
	}
	h := digestAlgorithms[algorithm].newHash()
	h.Write(content)
	return algorithm + ":" + hex.EncodeToString(h.Sum(nil))
}

// digestLike reports whether a reference is written as a digest (it
// carries an algorithm separator) rather than a tag, which never has one.
func digestLike(reference string) bool {
	return strings.Contains(reference, ":")
}

// splitDigestKey splits the storage key of a digest record,
// "<name>:<algorithm>:<hex>", into the repository name and the digest. ok
// is false for any other key, such as a tag record's "<name>:<tag>".
func splitDigestKey(key string) (name, digest string, ok bool) {
	repo, encoded := splitOCIRef(key)
	i := strings.LastIndex(repo, ":")
	if i < 0 {
		return "", "", false
	}
	digest = repo[i+1:] + ":" + encoded
	if !IsDigest(digest) {
		return "", "", false
	}
	return repo[:i], digest, true
}

func isLowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
