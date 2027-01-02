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

package grpc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	pb "github.com/jeremyhahn/go-quicbaas/api/proto"
	"github.com/jeremyhahn/go-quicbaas/pkg/service"
	"github.com/jeremyhahn/go-quicbaas/pkg/tenantctx"
)

// vectorFilterCase is the filter part of a HybridSearch or a SearchByMetadata
// request.
type vectorFilterCase struct {
	name       string
	filters    []*pb.MetadataFilter
	operator   string
	expression string
	wantField  string
}

// refusedVectorFilters holds every filter form the two searches cannot answer.
func refusedVectorFilters() []vectorFilterCase {
	equals := pb.FilterOperator_FILTER_OPERATOR_EQUALS
	valid := []*pb.MetadataFilter{{Key: "category", Value: "a"}}
	cases := []vectorFilterCase{
		{
			name:      "values",
			filters:   []*pb.MetadataFilter{{Key: "category", Values: []string{"a", "b"}}},
			wantField: "metadata_filters[0].values",
		},
		{
			name:      "values beside an equality",
			filters:   []*pb.MetadataFilter{{Key: "category", Operator: equals, Value: "a", Values: []string{"b"}}},
			wantField: "metadata_filters[0].values",
		},
		{
			name:      "expression in a filter",
			filters:   []*pb.MetadataFilter{{FilterExpression: "age > 25"}},
			wantField: "metadata_filters[0].filter_expression",
		},
		{
			name:      "empty key",
			filters:   []*pb.MetadataFilter{{Value: "a"}},
			wantField: "metadata_filters[0].key",
		},
		{
			name:      "same key twice",
			filters:   []*pb.MetadataFilter{{Key: "category", Value: "a"}, {Key: "category", Value: "b"}},
			wantField: "metadata_filters[1].key",
		},
		{name: "expression in the request", filters: valid, expression: "age > 25", wantField: "filter_expression"},
		{name: "expression alone", expression: "age > 25", wantField: "filter_expression"},
		{name: "OR", filters: valid, operator: "OR", wantField: "filter_operator"},
		{name: "unknown filter_operator", filters: valid, operator: "XOR", wantField: "filter_operator"},
	}
	for number, name := range pb.FilterOperator_name {
		op := pb.FilterOperator(number)
		if op == pb.FilterOperator_FILTER_OPERATOR_UNSPECIFIED || op == equals {
			continue
		}
		cases = append(cases, vectorFilterCase{
			name:      name,
			filters:   []*pb.MetadataFilter{{Key: "ok", Value: "x"}, {Key: "age", Operator: op, Value: "25"}},
			wantField: "metadata_filters[1].operator",
		})
	}
	return cases
}

// acceptedVectorFilters holds the equality forms, with the map each one gives.
func acceptedVectorFilters() map[string]struct {
	vectorFilterCase
	want map[string]interface{}
} {
	type accepted = struct {
		vectorFilterCase
		want map[string]interface{}
	}
	return map[string]accepted{
		"one key": {
			vectorFilterCase{filters: []*pb.MetadataFilter{{Key: "category", Value: "a"}}},
			map[string]interface{}{"category": "a"},
		},
		"two keys": {
			vectorFilterCase{
				filters: []*pb.MetadataFilter{
					{Key: "category", Operator: pb.FilterOperator_FILTER_OPERATOR_EQUALS, Value: "a"},
					{Key: "lang", Value: "en"},
				},
				operator: "AND",
			},
			map[string]interface{}{"category": "a", "lang": "en"},
		},
	}
}

func TestHybridSearch_RefusesUnsupportedFilters(t *testing.T) {
	for _, tt := range refusedVectorFilters() {
		t.Run(tt.name, func(t *testing.T) {
			srv, mockSvc := newMockTestServer(t)
			mockSvc.On("HybridSearch", mock.Anything, mock.Anything).
				Return(&service.HybridSearchResponse{}, nil).Maybe()

			err := srv.HybridSearch(&pb.HybridSearchRequest{
				Namespace:        "test-ns",
				QueryVector:      []float32{1},
				K:                1,
				MetadataFilters:  tt.filters,
				FilterOperator:   tt.operator,
				FilterExpression: tt.expression,
			}, NewMockHybridSearchStream(tenantctx.WithSystem(context.Background())))

			requireVectorInvalidArgument(t, err, tt.wantField)
			mockSvc.AssertNotCalled(t, "HybridSearch", mock.Anything, mock.Anything)
		})
	}
}

func TestSearchByMetadata_RefusesUnsupportedFilters(t *testing.T) {
	for _, tt := range refusedVectorFilters() {
		t.Run(tt.name, func(t *testing.T) {
			srv, mockSvc := newMockTestServer(t)
			mockSvc.On("SearchByMetadata", mock.Anything, mock.Anything).
				Return(&service.SearchByMetadataResponse{}, nil).Maybe()

			err := srv.SearchByMetadata(&pb.SearchByMetadataRequest{
				Namespace:        "test-ns",
				MetadataFilters:  tt.filters,
				FilterOperator:   tt.operator,
				FilterExpression: tt.expression,
			}, NewMockSearchByMetadataStream(tenantctx.WithSystem(context.Background())))

			requireVectorInvalidArgument(t, err, tt.wantField)
			mockSvc.AssertNotCalled(t, "SearchByMetadata", mock.Anything, mock.Anything)
		})
	}
}

func TestHybridSearch_PassesEqualityFilters(t *testing.T) {
	for name, tt := range acceptedVectorFilters() {
		t.Run(name, func(t *testing.T) {
			srv, mockSvc := newMockTestServer(t)
			mockSvc.On("HybridSearch", mock.Anything, mock.MatchedBy(func(req *service.HybridSearchRequest) bool {
				return assert.ObjectsAreEqual(tt.want, req.MetadataFilter) && req.FilterOperator == "AND"
			})).Return(&service.HybridSearchResponse{}, nil)

			err := srv.HybridSearch(&pb.HybridSearchRequest{
				Namespace:       "test-ns",
				QueryVector:     []float32{1},
				K:               1,
				MetadataFilters: tt.filters,
				FilterOperator:  tt.operator,
			}, NewMockHybridSearchStream(tenantctx.WithSystem(context.Background())))

			require.NoError(t, err)
			mockSvc.AssertExpectations(t)
		})
	}
}

func TestSearchByMetadata_PassesEqualityFilters(t *testing.T) {
	for name, tt := range acceptedVectorFilters() {
		t.Run(name, func(t *testing.T) {
			srv, mockSvc := newMockTestServer(t)
			mockSvc.On("SearchByMetadata", mock.Anything, mock.MatchedBy(func(req *service.SearchByMetadataRequest) bool {
				return assert.ObjectsAreEqual(tt.want, req.Filters) && req.FilterOperator == "AND"
			})).Return(&service.SearchByMetadataResponse{}, nil)

			err := srv.SearchByMetadata(&pb.SearchByMetadataRequest{
				Namespace:       "test-ns",
				MetadataFilters: tt.filters,
				FilterOperator:  tt.operator,
			}, NewMockSearchByMetadataStream(tenantctx.WithSystem(context.Background())))

			require.NoError(t, err)
			mockSvc.AssertExpectations(t)
		})
	}
}
