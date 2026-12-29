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

import (
	"github.com/jeremyhahn/go-quicbaas/pkg/container"
)

// sandboxSecurityHolder is implemented by every backend that carries an
// operator-configured SandboxSecurity: the ACP backends and the OpenVINO tool
// backend.
type sandboxSecurityHolder interface {
	sandboxSecurity() container.SandboxSecurity
}

// sandboxSecurity returns the operator's privilege policy for this backend.
func (b *ACPBackend) sandboxSecurity() container.SandboxSecurity { return b.config.SandboxSecurity }

// sandboxSecurity returns the operator's privilege policy for this backend.
func (b *OpenVINOBackend) sandboxSecurity() container.SandboxSecurity {
	return b.config.SandboxSecurity
}

// sandboxSecurityFor returns the privilege policy for a container the
// orchestrator launches itself on behalf of backend: the backend's own
// configured policy when it carries one (ACP, OpenVINO), and the secure
// zero-value default for every other backend.
//
// A LOCAL OPENVINO BACKEND TAKES THIS PATH: SpawnSession treats only an ACP
// backend holding a runtime as launching its own container, so recognizing
// ACP alone here would drop an operator's configured limit to the default.
func sandboxSecurityFor(backend AgentBackend) container.SandboxSecurity {
	if holder, ok := backend.(sandboxSecurityHolder); ok {
		return holder.sandboxSecurity()
	}
	return container.SandboxSecurity{}
}
