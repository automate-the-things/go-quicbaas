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

package service

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jeremyhahn/go-quicbaas/pkg/api"
	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
)

const (
	// DefaultScanLimit is the number of entities ScanIndex returns when the
	// request names no limit.
	DefaultScanLimit = 100

	// MaxScanLimit is the largest limit ScanIndex accepts.
	MaxScanLimit = 10000
)

// scanFieldKind orders the values of an indexed field: numbers, then text,
// then every other JSON value.
type scanFieldKind int

const (
	scanFieldNumber scanFieldKind = iota
	scanFieldText
	scanFieldOther
)

// scanMatch is one entity in range, with the field value it is ordered by.
type scanMatch struct {
	key    string
	entity *Entity
	kind   scanFieldKind
	number float64
	text   string
}

// ScanIndex sends the entities of one type, in the caller's tenant, that have
// the top-level JSON field IndexName with a value in [StartKey, EndKey). An
// empty bound is open. They are ordered by that value, then by ID.
func (q *queryService) ScanIndex(ctx context.Context, req *ScanRequest, stream chan<- *ScanResponse) error {
	defer close(stream)

	start := time.Now()
	if q.svc.metrics != nil {
		q.svc.metrics.activeRequests.Inc()
		defer func() {
			q.svc.metrics.activeRequests.Dec()
			q.svc.metrics.requestDuration.With("ScanIndex").Observe(time.Since(start).Seconds())
		}()
	}

	resp, outcome, err := q.scanIndex(ctx, req)
	if err == nil {
		select {
		case stream <- resp:
		case <-ctx.Done():
			outcome, err = "error", ctx.Err()
		}
	}
	if q.svc.metrics != nil {
		q.svc.metrics.requestsTotal.With("ScanIndex", outcome).Inc()
	}
	return err
}

// scanIndex answers a scan and names its outcome for the request metric.
func (q *queryService) scanIndex(ctx context.Context, req *ScanRequest) (*ScanResponse, string, error) {
	const op = "service.ScanIndex"

	if err := validateScanIndexRequest(req); err != nil {
		return nil, "invalid", &errors.QBError{Code: errors.ErrInvalidInput, Op: op, Err: err}
	}
	limit := req.Limit
	if limit == 0 {
		limit = DefaultScanLimit
	}
	shardID := req.ShardID
	if shardID == 0 {
		shardID = 1
	}

	// The caller's tenant keyspace, from the resolver the writes use.
	prefix, err := q.svc.keyspaceResolver.BuildPrefix(ctx, req.EntityType)
	if err != nil {
		return nil, "invalid", err
	}
	client, err := q.svc.qrdbForShard(shardID)
	if err != nil {
		return nil, "error", &errors.QBError{Code: errors.ErrRaft, Op: op, Err: err}
	}
	stored, err := client.KV().Scan(ctx, string(prefix))
	if err != nil {
		return nil, "error", &errors.QBError{Code: errors.ErrRaft, Op: op, Err: err}
	}

	var matches []scanMatch
	for key, data := range stored {
		match, ok := matchScan(data, req)
		if !ok {
			continue
		}
		// A key without a numeric entity ID is returned with ID 0, as Query does.
		id, parseErr := strconv.ParseUint(key[strings.LastIndex(key, ":")+1:], 10, 64)
		if parseErr != nil {
			id = 0
		}
		match.key = key
		match.entity = &Entity{EntityType: req.EntityType, ID: id, Data: data}
		matches = append(matches, match)
	}
	slices.SortFunc(matches, func(a, b scanMatch) int {
		return cmp.Or(
			cmp.Compare(a.kind, b.kind),
			cmp.Compare(a.number, b.number),
			cmp.Compare(a.text, b.text),
			cmp.Compare(a.entity.ID, b.entity.ID),
			cmp.Compare(a.key, b.key),
		)
	})

	resp := &ScanResponse{Entities: []*Entity{}, TotalCount: uint64(len(matches))}
	for _, match := range matches[:min(uint64(len(matches)), limit)] {
		resp.Entities = append(resp.Entities, match.entity)
	}
	return resp, "success", nil
}

func validateScanIndexRequest(req *ScanRequest) error {
	switch {
	case req == nil:
		return &api.NilInputError{Name: "request"}
	case req.EntityType == "":
		return &api.RequiredFieldError{Field: "entity_type"}
	case req.IndexName == "":
		return &api.RequiredFieldError{Field: "index_name"}
	case req.Limit > MaxScanLimit:
		return api.NewInvalidInputError("limit cannot exceed " + strconv.Itoa(MaxScanLimit))
	}
	return nil
}

// matchScan reports whether a stored document has the scanned field with a
// value in the request's range. A JSON number is compared as a number and a
// JSON string as text; a bound that is not a number admits no number, and a
// bound of any kind admits no other JSON value.
func matchScan(data []byte, req *ScanRequest) (scanMatch, bool) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		return scanMatch{}, false
	}
	raw, ok := doc[req.IndexName]
	if !ok {
		return scanMatch{}, false
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return scanMatch{}, false
	}

	switch v := value.(type) {
	case float64:
		match := scanMatch{kind: scanFieldNumber, number: v}
		if len(req.StartKey) > 0 {
			from, err := strconv.ParseFloat(string(req.StartKey), 64)
			if err != nil || !(v >= from) {
				return scanMatch{}, false
			}
		}
		if len(req.EndKey) > 0 {
			to, err := strconv.ParseFloat(string(req.EndKey), 64)
			if err != nil || !(v < to) {
				return scanMatch{}, false
			}
		}
		return match, true
	case string:
		if len(req.StartKey) > 0 && v < string(req.StartKey) {
			return scanMatch{}, false
		}
		if len(req.EndKey) > 0 && v >= string(req.EndKey) {
			return scanMatch{}, false
		}
		return scanMatch{kind: scanFieldText, text: v}, true
	default:
		if len(req.StartKey) > 0 || len(req.EndKey) > 0 {
			return scanMatch{}, false
		}
		return scanMatch{kind: scanFieldOther, text: string(raw)}, true
	}
}
