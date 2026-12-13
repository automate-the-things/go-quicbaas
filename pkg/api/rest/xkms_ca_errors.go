//go:build rest

package rest

import "github.com/jeremyhahn/go-quicbaas/pkg/api/xkmsca"

// The XKMS CA adapter moved to pkg/api/xkmsca. These names keep the rest
// package's exported XKMS CA errors, so errors.Is and errors.As against
// them still match what the adapter returns.

// ErrXKMSCANilRequest is returned when a CA request is nil.
var ErrXKMSCANilRequest = xkmsca.ErrXKMSCANilRequest

// ErrXKMSCAMissingCSR is returned when an issue request has no CSR.
var ErrXKMSCAMissingCSR = xkmsca.ErrXKMSCAMissingCSR

// ErrXKMSCAMissingCommonName is returned when a request has no common name.
var ErrXKMSCAMissingCommonName = xkmsca.ErrXKMSCAMissingCommonName

// ErrXKMSCAMissingSerial is returned when a request has no serial number.
var ErrXKMSCAMissingSerial = xkmsca.ErrXKMSCAMissingSerial

// XKMSCAOperationError wraps a failed CA operation.
type XKMSCAOperationError = xkmsca.XKMSCAOperationError

// XKMSCATenantError reports a CA call outside the caller's tenant.
type XKMSCATenantError = xkmsca.XKMSCATenantError

// XKMSCAInvalidSerialError reports a serial number that does not parse.
type XKMSCAInvalidSerialError = xkmsca.XKMSCAInvalidSerialError
