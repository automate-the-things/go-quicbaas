// Copyright 2025 Jeremy Hahn
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package grpc

import (
	"time"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/orchestration"
)

// The conversions a gRPC service built outside this package shares with the
// ones built here, so both answer one error, time, page or facet map the same
// way. pkg/sdlc/api is the first such service.

// StatusError maps a QBError to its gRPC status; a status error passes
// through and any other error is Internal.
func StatusError(err error) error { return toProtoError(err) }

// ReferenceStatus maps the service layer's reference errors; ok is false for
// any other error.
func ReferenceStatus(err error) (mapped error, ok bool) { return referenceStatus(err) }

// AgentCatalogStatus maps one of the agent catalog's own refusals; ok is false
// for any other error.
func AgentCatalogStatus(err error) (mapped error, ok bool) {
	if !isAgentCatalogError(err) {
		return nil, false
	}
	return agentCatalogStatusError(err), true
}

// UnixSeconds renders a time as Unix seconds, and the zero time as 0.
func UnixSeconds(t time.Time) int64 { return unixOrZero(t) }

// PageInt32 narrows a page count or offset to its wire form.
func PageInt32(n int) int32 { return pageInt32(n) }

// PageFromRPC reads a list request's paging fields into a Page; a field that
// does not parse is InvalidArgument.
func PageFromRPC(limit, offset int32, sortField, query string) (*orchestration.Page, error) {
	return pageFromRPC(limit, offset, sortField, query)
}

// ListStatusError maps a list RPC's service error: a refused paging parameter
// is InvalidArgument, anything else goes through convert.
func ListStatusError(err error, convert func(error) error) error {
	return convertListError(err, convert)
}

// FacetsToProto renders a page's facet counts; nil stays nil.
func FacetsToProto(facets orchestration.Facets) map[string]*pb.FacetCounts {
	return facetsToProto(facets)
}

// ResponseNarrower narrows int fields to their wire form while a response
// literal is built. The first field that does not fit is kept as an Internal
// status, so the caller checks Err once, after the literal.
type ResponseNarrower struct{ narrow responseNarrower }

// Int32 narrows value, or answers 0 and keeps the failure naming field.
func (n *ResponseNarrower) Int32(field string, value int) int32 { return n.narrow.int32(field, value) }

// Err returns the first failure, or nil when every field fit.
func (n *ResponseNarrower) Err() error { return n.narrow.err() }
