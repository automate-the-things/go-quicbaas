package processunit

import (
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"os"
	"strings"
)

// newDigestHash returns the hash a validated digest's algorithm names.
func newDigestHash(digest string) (hash.Hash, error) {
	if err := ValidateDigest(digest); err != nil {
		return nil, err
	}
	alg, _, _ := strings.Cut(digest, ":")
	switch alg {
	case "sha256":
		return sha256.New(), nil
	case "sha384":
		return sha512.New384(), nil
	default:
		return sha512.New(), nil
	}
}

// VerifyBinary checks that the regular file at path hashes to digest. A
// symlink at the last element, a non-regular file and a mismatch are
// refused; a mismatch returns a *BinaryMismatchError.
func VerifyBinary(path, digest string) error {
	h, err := newDigestHash(digest)
	if err != nil {
		return fieldErr("binary.digest", "%v", err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("processunit: binary %s: %w", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("processunit: binary %s is a symlink", path)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("processunit: binary %s is not a regular file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("processunit: binary %s: %w", path, err)
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return fmt.Errorf("processunit: binary %s: %w", path, err)
	}
	if !os.SameFile(info, opened) {
		return fmt.Errorf("processunit: binary %s changed while it was opened", path)
	}
	if _, err := io.Copy(h, f); err != nil {
		return fmt.Errorf("processunit: binary %s: %w", path, err)
	}
	alg, _, _ := strings.Cut(digest, ":")
	got := alg + ":" + hex.EncodeToString(h.Sum(nil))
	if got != digest {
		return &BinaryMismatchError{Path: path, Want: digest, Got: got}
	}
	return nil
}
