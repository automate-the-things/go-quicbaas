//go:build rest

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

package rest

import (
	"context"
	"net/http"
)

// NodeLinkTrustResponse is the body of GET /api/v1/xkms/ca/node-link-trust:
// the CA certificates (PEM) of every control-plane member that may dial a
// fleet node's link.
type NodeLinkTrustResponse struct {
	BundlePEM []byte `json:"bundle_pem"`
}

// NodeLinkTrustUnavailableError reports that this server has no source of
// the control-plane members' CAs installed yet.
type NodeLinkTrustUnavailableError struct{}

// Error implements the error interface.
func (e *NodeLinkTrustUnavailableError) Error() string {
	return "the control-plane member CAs are not available on this server"
}

// SetNodeLinkTrustSource installs the read of the control-plane members' CAs
// that GET /api/v1/xkms/ca/node-link-trust serves. Passing nil removes it.
func (s *Server) SetNodeLinkTrustSource(read func(context.Context) ([]byte, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nodeLinkTrust = read
}

// nodeLinkTrustSource returns the installed read, or nil.
func (s *Server) nodeLinkTrustSource() func(context.Context) ([]byte, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.nodeLinkTrust
}

// HandleXKMSGetNodeLinkTrust handles GET /api/v1/xkms/ca/node-link-trust. It
// reads the member CAs at the request, so a remote `quicbaas fleet deploy`
// writes the set current now. A set that is incomplete (a member's CA not
// yet published) answers 503 with the error naming the missing members, so
// the caller may read again; it is never served partially.
func (s *Server) HandleXKMSGetNodeLinkTrust(w http.ResponseWriter, r *http.Request) {
	read := s.nodeLinkTrustSource()
	if read == nil {
		respondXKMSError(w, http.StatusServiceUnavailable, &NodeLinkTrustUnavailableError{})
		return
	}
	bundle, err := read(r.Context())
	if err != nil {
		respondXKMSError(w, http.StatusServiceUnavailable, err)
		return
	}
	respondXKMSJSON(w, http.StatusOK, &NodeLinkTrustResponse{BundlePEM: bundle})
}
