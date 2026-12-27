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

package server

import (
	"github.com/jeremyhahn/go-quicbaas/pkg/profile"
	"github.com/jeremyhahn/go-quicbaas/pkg/sdlc"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
)

// wireProjectBindings binds the SDLC binding store onto the project service
// as its project-in-use checker, so deleting a bound project is refused
// (go-quicbaas#891).
//
// It runs whether or not the SDLC module is enabled: bindings persist in the
// tenant keyspace, and a node with the module off still serves deletes of
// projects another node, or an earlier boot, bound. A node with no qrdb node,
// or one with no tenant store resolver, has no binding store, so no binding
// can exist. A composed engine profile's checker is wired here too; the
// project service takes one checker, so a second is refused.
func (s *Server) wireProjectBindings(svc service.QuicBaaS) error {
	if svc == nil {
		return nil
	}
	var checker service.ProjectInUseChecker
	var owners []string
	if s.currentStoreResolver() != nil {
		store, err := sdlc.NewStore(s.liveTenantStoreResolver())
		if err != nil {
			return &SDLCInitError{Component: "project binding reader", Cause: err}
		}
		checker, owners = store, append(owners, "sdlc")
	}
	for _, p := range s.opts.profiles {
		c, err := p.InUseChecker(profileHost{s})
		if err != nil {
			return &profile.StartError{Profile: p.Name(), Component: "project-in-use checker", Cause: err}
		}
		if c != nil {
			checker, owners = c, append(owners, p.Name())
		}
	}
	if len(owners) > 1 {
		return &profile.InUseCheckerConflictError{Owners: owners}
	}
	if checker != nil {
		svc.SetProjectBindingReader(checker)
	}
	return nil
}
