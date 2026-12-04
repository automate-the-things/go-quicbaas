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

// Package main provides the input path for the Shamir shares and recovery
// keys of the barrier share verbs (unseal-shares, root-token and recovery
// recover).
//
// The share verbs keep each share or recovery key in protected memory until
// the go-qrdb request literal: --shares-file (or "-" for standard input) is
// read straight into a protected buffer and split into one protected buffer
// per share, and --share argv values are copied into protected buffers and
// the flag's package global cleared. The buffers are destroyed after the
// client call.
package main

import (
	"bytes"
	"fmt"
	"io"
	"os"

	secure "github.com/jeremyhahn/go-xkms/sdk/go/secure"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

// maxShareLineBytes caps one line of a --shares-file. The file is streamed
// line by line through one protected buffer of this size, so comments and
// blank lines never count toward a whole-file limit; only a single line
// longer than this (far above any real share) is refused.
const maxShareLineBytes = 64 << 10

// resolvedShares holds each share or recovery key in protected memory, in
// input order.
type resolvedShares []*secure.Buffer

// fields returns the shares as the []string a go-qrdb transport request
// field takes, in order. It is the CLI's one bytes-to-string conversion of a
// share, because the go-qrdb sdk/go transport request types declare Shares
// and Keys as []string; call it only inside the request literal, so the
// shares stay in protected memory until the client call.
func (s resolvedShares) fields() []string {
	out := make([]string, len(s))
	for i, b := range s {
		//secure:unwiped injected-interface the go-qrdb sdk/go transport request share fields (Shares, Keys) are []string, so the copy the request carries is unwipeable.
		_ = b.WithBytes(func(v []byte) error { out[i] = string(v); return nil })
	}
	return out
}

// release destroys every share buffer.
func (s resolvedShares) release() {
	for _, b := range s {
		b.Destroy()
	}
}

// resolveShares enforces the --share / --shares-file invariants and returns
// the shares in protected memory. argv points at the --share flag's package
// global; it is set to nil whatever happens, so no global keeps a share (the
// argv strings themselves cannot be wiped). op names the invoking verb so
// the error points at the command the operator actually ran. The returned
// release destroys the buffers and is never nil; callers defer it past the
// client call.
func resolveShares(argv *[]string, sharesFile, op string) (resolvedShares, func(), error) {
	given := *argv
	*argv = nil
	hasFlag := len(given) > 0
	hasFile := sharesFile != ""
	if hasFlag && hasFile {
		return nil, func() {}, &BarrierShareInputError{
			Op:     op,
			Reason: "exactly one of --share (repeatable) or --shares-file is allowed",
		}
	}
	if !hasFlag && !hasFile {
		return nil, func() {}, &BarrierShareInputError{
			Op:     op,
			Reason: "one of --share (repeatable) or --shares-file is required",
		}
	}
	if hasFile {
		return readSharesFile(sharesFile, op)
	}
	shares := make(resolvedShares, 0, len(given))
	for _, s := range given {
		b := []byte(s)
		buf, err := secure.NewBufferFromBytes(b)
		if err != nil {
			secure.Wipe(b)
			shares.release()
			return nil, func() {}, errors.Wrapf(err, errors.ErrInternal, op,
				"failed to move the shares into protected memory")
		}
		shares = append(shares, buf)
	}
	return shares, shares.release, nil
}

// readSharesFile reads one share per line from path. Blank lines and
// '#' comments are skipped. The literal path "-" reads from stdin. op names
// the invoking verb and rides on the returned errors. The input never
// leaves protected memory: the file is streamed through one protected line
// buffer (a line is capped at maxShareLineBytes) and each share copied into
// its own.
// The returned release destroys the share buffers and is never nil.
func readSharesFile(path, op string) (resolvedShares, func(), error) {
	noop := func() {}
	var src io.Reader
	if path == "-" {
		src = os.Stdin
	} else {
		f, err := os.Open(path) // #nosec G304 -- operator-named shares file
		if err != nil {
			return nil, noop, &BarrierSharesFileError{Path: path, Op: op, Err: err}
		}
		defer func() { _ = f.Close() }()
		src = f
	}

	// The file is streamed through one protected line buffer, so only a
	// single line is capped: comments and blank lines cost nothing. One
	// byte over the cap holds a line of exactly the cap plus its newline.
	scratch, err := secure.NewBuffer(maxShareLineBytes + 1)
	if err != nil {
		return nil, noop, errors.Wrapf(err, errors.ErrInternal, op,
			"failed to move the shares into protected memory")
	}
	defer scratch.Destroy()

	//secure:unborrowed allocates-protected the shares file is read straight into the scratch protected buffer.
	dst := scratch.Bytes()
	var shares resolvedShares
	fail := func(e error) (resolvedShares, func(), error) {
		shares.release()
		return nil, noop, e
	}
	// take keeps one share line; NewBufferFromBytes copies into its own
	// locked allocation and wipes the source window.
	take := func(line []byte) error {
		line = bytes.TrimSpace(line)
		if len(line) == 0 || line[0] == '#' {
			return nil
		}
		buf, err := secure.NewBufferFromBytes(line)
		if err != nil {
			return errors.Wrapf(err, errors.ErrInternal, op,
				"failed to move the shares into protected memory")
		}
		shares = append(shares, buf)
		return nil
	}

	n := 0
	eof := false
	for !eof {
		m, rerr := src.Read(dst[n:])
		n += m
		if rerr == io.EOF {
			eof = true
		} else if rerr != nil {
			return fail(&BarrierSharesFileError{Path: path, Op: op, Err: rerr})
		}
		// Hand over every complete line, then move the partial tail to
		// the front and wipe what it left behind.
		start := 0
		for {
			i := bytes.IndexByte(dst[start:n], '\n')
			if i < 0 {
				break
			}
			if err := take(dst[start : start+i]); err != nil {
				return fail(err)
			}
			start += i + 1
		}
		if start > 0 {
			rem := copy(dst, dst[start:n])
			clear(dst[rem:n])
			n = rem
		}
		if n == len(dst) {
			return fail(&BarrierSharesFileError{Path: path, Op: op,
				Err: fmt.Errorf("a line exceeds the %d-byte limit", maxShareLineBytes)})
		}
	}
	if err := take(dst[:n]); err != nil {
		return fail(err)
	}
	clear(dst[:n])

	if len(shares) == 0 {
		return nil, noop, &BarrierSharesFileEmptyError{Path: path, Op: op}
	}
	return shares, shares.release, nil
}
