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

package orchestration

import "errors"

// testDigest is a well-formed SHA-256 OCI content digest.
const testDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// otherDigest is a second, distinct well-formed digest.
const otherDigest = "sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

// errNoExecInThisTest is what a fake container runtime answers when a test
// that arranged no container command is asked to run one. Answering an empty
// success instead would let a caller's command silently do nothing and the
// test pass on it.
var errNoExecInThisTest = errors.New("this fake runs no container commands")

// credentialFixture stands for a pooled account credential: it must never
// appear where an unprivileged local user or a log reader can see it.
const credentialFixture = "fixture-credential-value"
