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

// Package main provides CLI-specific typed errors for the QuicBaaS CLI.
package main

import (
	stderrors "errors"
	"fmt"
	"io"
	"strings"

	"github.com/jeremyhahn/go-quicbaas/pkg/errors"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// printCommandError writes a command's error as the CLI's top-level error
// line. An error carrying an error code reads the same on every transport:
// the SDK's error already renders its upper-case code first, and the gRPC
// client's error renders its code after the operation in lower case, so the
// upper-case code is printed in front of it.
func printCommandError(w io.Writer, err error) {
	var sdkErr *sdkerrors.QBError
	if stderrors.As(err, &sdkErr) {
		fmt.Fprintf(w, "Error: %v\n", err)
		return
	}
	var qb *errors.QBError
	if stderrors.As(err, &qb) {
		fmt.Fprintf(w, "Error: %s: %v\n", strings.ToUpper(qb.Code.String()), err)
		return
	}
	fmt.Fprintf(w, "Error: %v\n", err)
}

// UnsupportedAlgorithmError indicates an unsupported cryptographic algorithm.
type UnsupportedAlgorithmError struct {
	Algorithm string
}

// Error implements the error interface.
func (e *UnsupportedAlgorithmError) Error() string {
	return "unsupported algorithm: " + e.Algorithm
}

// NewUnsupportedAlgorithmError creates a QBError for an unsupported algorithm.
func NewUnsupportedAlgorithmError(op, algorithm string) *errors.QBError {
	return &errors.QBError{
		Code: errors.ErrInvalidInput,
		Op:   op,
		Err:  &UnsupportedAlgorithmError{Algorithm: algorithm},
	}
}

// InvalidDayFormatError indicates an invalid day format in a duration string.
type InvalidDayFormatError struct {
	Value string
}

// Error implements the error interface.
func (e *InvalidDayFormatError) Error() string {
	return "invalid day format: " + e.Value
}

// NewInvalidDayFormatError creates a QBError for an invalid day format.
func NewInvalidDayFormatError(op, value string) *errors.QBError {
	return &errors.QBError{
		Code: errors.ErrInvalidInput,
		Op:   op,
		Err:  &InvalidDayFormatError{Value: value},
	}
}

// NegativeDurationError indicates a duration value that cannot be negative.
type NegativeDurationError struct {
	Value string
}

// Error implements the error interface.
func (e *NegativeDurationError) Error() string {
	return "grace period cannot be negative: " + e.Value
}

// NewNegativeDurationError creates a QBError for a negative duration value.
func NewNegativeDurationError(op, value string) *errors.QBError {
	return &errors.QBError{
		Code: errors.ErrInvalidInput,
		Op:   op,
		Err:  &NegativeDurationError{Value: value},
	}
}

// InvalidDurationFormatError indicates an invalid duration format string.
type InvalidDurationFormatError struct {
	Value string
}

// Error implements the error interface.
func (e *InvalidDurationFormatError) Error() string {
	return "invalid duration format: " + e.Value
}

// NewInvalidDurationFormatError creates a QBError for an invalid duration format.
func NewInvalidDurationFormatError(op, value string) *errors.QBError {
	return &errors.QBError{
		Code: errors.ErrInvalidInput,
		Op:   op,
		Err:  &InvalidDurationFormatError{Value: value},
	}
}

// UnsupportedOutputFormatError indicates an unsupported output format.
type UnsupportedOutputFormatError struct {
	Format string
}

// Error implements the error interface.
func (e *UnsupportedOutputFormatError) Error() string {
	return "unsupported output format: " + e.Format
}

// NewUnsupportedOutputFormatError creates a QBError for an unsupported output format.
func NewUnsupportedOutputFormatError(op, format string) *errors.QBError {
	return &errors.QBError{
		Code: errors.ErrInvalidInput,
		Op:   op,
		Err:  &UnsupportedOutputFormatError{Format: format},
	}
}

// KeyNotFoundError indicates a key was not found in storage.
type KeyNotFoundError struct{}

// Error implements the error interface.
func (e *KeyNotFoundError) Error() string {
	return "key not found"
}

// NewKeyNotFoundError creates a QBError for a missing key.
func NewKeyNotFoundError(op string) *errors.QBError {
	return &errors.QBError{
		Code: errors.ErrNotFound,
		Op:   op,
		Err:  &KeyNotFoundError{},
	}
}

// InvalidFilterFormatError indicates an invalid metadata filter format.
type InvalidFilterFormatError struct {
	Filter string
}

// Error implements the error interface.
func (e *InvalidFilterFormatError) Error() string {
	return fmt.Sprintf("invalid filter format: %s (expected key=value)", e.Filter)
}

// NewInvalidFilterFormatError creates a QBError for an invalid filter format.
func NewInvalidFilterFormatError(op, filter string) *errors.QBError {
	return &errors.QBError{
		Code: errors.ErrInvalidInput,
		Op:   op,
		Err:  &InvalidFilterFormatError{Filter: filter},
	}
}

// NoMetadataProvidedError indicates no metadata was provided for an update operation.
type NoMetadataProvidedError struct{}

// Error implements the error interface.
func (e *NoMetadataProvidedError) Error() string {
	return "no metadata provided; use --metadata or --metadata-json"
}

// NewNoMetadataProvidedError creates a QBError for missing metadata.
func NewNoMetadataProvidedError(op string) *errors.QBError {
	return &errors.QBError{
		Code: errors.ErrInvalidInput,
		Op:   op,
		Err:  &NoMetadataProvidedError{},
	}
}

// FilterRequiredError indicates at least one metadata filter is required.
type FilterRequiredError struct{}

// Error implements the error interface.
func (e *FilterRequiredError) Error() string {
	return "at least one --filter is required"
}

// NewFilterRequiredError creates a QBError for a missing required filter.
func NewFilterRequiredError(op string) *errors.QBError {
	return &errors.QBError{
		Code: errors.ErrInvalidInput,
		Op:   op,
		Err:  &FilterRequiredError{},
	}
}

// NodeAlreadyExistsError indicates a node with the given ID already exists.
type NodeAlreadyExistsError struct {
	NodeID string
}

// Error implements the error interface.
func (e *NodeAlreadyExistsError) Error() string {
	return fmt.Sprintf("node '%s' already exists", e.NodeID)
}

// NewNodeAlreadyExistsError creates a QBError for a duplicate node.
func NewNodeAlreadyExistsError(op, nodeID string) *errors.QBError {
	return &errors.QBError{
		Code: errors.ErrAlreadyExists,
		Op:   op,
		Err:  &NodeAlreadyExistsError{NodeID: nodeID},
	}
}

// InvalidMetadataJSONError indicates invalid JSON in metadata input.
type InvalidMetadataJSONError struct {
	Cause error
}

// Error implements the error interface.
func (e *InvalidMetadataJSONError) Error() string {
	return fmt.Sprintf("invalid metadata JSON: %v", e.Cause)
}

// Unwrap returns the underlying cause for errors.Is and errors.As support.
func (e *InvalidMetadataJSONError) Unwrap() error {
	return e.Cause
}

// NewInvalidMetadataJSONError creates a QBError for invalid metadata JSON.
func NewInvalidMetadataJSONError(op string, cause error) *errors.QBError {
	return &errors.QBError{
		Code: errors.ErrInvalidInput,
		Op:   op,
		Err:  &InvalidMetadataJSONError{Cause: cause},
	}
}

// JobFailedError indicates that an orchestration job failed.
type JobFailedError struct {
	JobID   string
	Message string
}

// Error implements the error interface.
func (e *JobFailedError) Error() string {
	if e.Message != "" {
		return "job " + e.JobID + " failed: " + e.Message
	}
	return "job " + e.JobID + " failed"
}

// NewJobFailedError creates a QBError for a failed orchestration job.
func NewJobFailedError(op, jobID, message string) *errors.QBError {
	return &errors.QBError{
		Code: errors.ErrInternal,
		Op:   op,
		Err:  &JobFailedError{JobID: jobID, Message: message},
	}
}
