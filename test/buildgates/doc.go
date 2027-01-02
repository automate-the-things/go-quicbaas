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

// Package buildgates holds repository-level structural tests: assertions
// about the CI workflows, the Makefile and the scripts, which no Go package
// owns. The tests read the repository's files, and some run make, a shell or
// git on them, with local fakes in place of tools such as docker and of the
// services a script calls. They run in `make test`.
package buildgates
