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

// Package inference re-exports pkg/inference, the extension point for an HTTP
// inference provider:
//
//	"github.com/jeremyhahn/go-quicbaas/pkg/inference"
//
// becomes:
//
//	"github.com/jeremyhahn/go-quicbaas/sdk/go/inference"
//
// An adapter outside this repository implements APIInferenceBackend and calls
// Register from its init. Every symbol is an alias, so the server finds the
// adapter in the same Default registry.
//
// A credential is passed as a SecretRef, never as a raw key.
package inference

import (
	pkginference "github.com/jeremyhahn/go-quicbaas/pkg/inference"
)

// The provider contract, its registry, its data types and its typed errors.
type (
	// APIInferenceBackend is the contract every inference provider adapter implements.
	APIInferenceBackend = pkginference.APIInferenceBackend

	// Factory constructs an APIInferenceBackend from a Config.
	Factory = pkginference.Factory

	// Registry maps a provider name to its Factory.
	Registry = pkginference.Registry

	// Role identifies the speaker of a Message.
	Role = pkginference.Role

	// FinishReason explains why generation stopped.
	FinishReason = pkginference.FinishReason

	// Capability is a feature a Model advertises.
	Capability = pkginference.Capability

	// Model describes one model a provider advertises.
	Model = pkginference.Model

	// Message is one entry of the conversation sent to a provider.
	Message = pkginference.Message

	// Tool describes a callable tool exposed to the model.
	Tool = pkginference.Tool

	// GenerateRequest is the canonical inference request.
	GenerateRequest = pkginference.GenerateRequest

	// Usage reports the tokens a completed request used.
	Usage = pkginference.Usage

	// GenerateResponse is the canonical non-streaming response.
	GenerateResponse = pkginference.GenerateResponse

	// GenerateChunk is one delta of a streaming response.
	GenerateChunk = pkginference.GenerateChunk

	// SecretRef names a credential in the secrets engine; it never holds the key.
	SecretRef = pkginference.SecretRef

	// Config is what a Factory receives for one configured provider.
	Config = pkginference.Config

	// ProviderNotRegisteredError names a provider with no registered factory.
	ProviderNotRegisteredError = pkginference.ProviderNotRegisteredError

	// ProviderAlreadyRegisteredError names a provider registered twice.
	ProviderAlreadyRegisteredError = pkginference.ProviderAlreadyRegisteredError

	// InvalidProviderConfigError names the Config field that failed validation.
	InvalidProviderConfigError = pkginference.InvalidProviderConfigError
)

// The canonical roles, finish reasons and capabilities.
const (
	// RoleSystem marks the instructions that frame the conversation.
	RoleSystem = pkginference.RoleSystem

	// RoleUser marks an end-user input.
	RoleUser = pkginference.RoleUser

	// RoleAssistant marks a prior model output replayed as context.
	RoleAssistant = pkginference.RoleAssistant

	// RoleTool marks the result of a tool invocation.
	RoleTool = pkginference.RoleTool

	// FinishReasonStop means the model ended its turn.
	FinishReasonStop = pkginference.FinishReasonStop

	// FinishReasonLength means the token limit was reached.
	FinishReasonLength = pkginference.FinishReasonLength

	// FinishReasonToolUse means the model wants to call a tool.
	FinishReasonToolUse = pkginference.FinishReasonToolUse

	// FinishReasonError means a provider error aborted generation.
	FinishReasonError = pkginference.FinishReasonError

	// CapabilityTools means the model supports tool calling.
	CapabilityTools = pkginference.CapabilityTools

	// CapabilityVision means the model accepts image inputs.
	CapabilityVision = pkginference.CapabilityVision

	// CapabilityThinking means the model exposes a separate thinking channel.
	CapabilityThinking = pkginference.CapabilityThinking

	// CapabilityStreaming means the model supports streaming.
	CapabilityStreaming = pkginference.CapabilityStreaming
)

// The sentinel errors, the Default registry and the registry functions.
var (
	// ErrProviderNotRegistered is returned for a provider with no registered factory.
	ErrProviderNotRegistered = pkginference.ErrProviderNotRegistered

	// ErrProviderAlreadyRegistered is returned when a provider name is registered twice.
	ErrProviderAlreadyRegistered = pkginference.ErrProviderAlreadyRegistered

	// ErrInvalidProviderConfig is returned when a Config fails validation.
	ErrInvalidProviderConfig = pkginference.ErrInvalidProviderConfig

	// ErrNilFactory is returned when a nil Factory is registered.
	ErrNilFactory = pkginference.ErrNilFactory

	// ErrEmptyProvider is returned when the provider name is empty.
	ErrEmptyProvider = pkginference.ErrEmptyProvider

	// Default is the registry the server reads.
	Default = pkginference.Default

	// NewRegistry returns an empty Registry.
	NewRegistry = pkginference.NewRegistry

	// Register adds a Factory to Default under a provider name.
	Register = pkginference.Register

	// MustRegister is Register, and panics on an error.
	MustRegister = pkginference.MustRegister

	// Create builds the backend a Config names from Default.
	Create = pkginference.Create

	// Providers returns the provider names in Default, sorted.
	Providers = pkginference.Providers
)
