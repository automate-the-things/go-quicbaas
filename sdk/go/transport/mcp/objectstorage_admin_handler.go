// Copyright (c) 2025 Jeremy Hahn
// SPDX-License-Identifier: AGPL-3.0-only

package mcp

// objectStorageAdminServiceName is the SDK service identifier for object
// storage administration.
const objectStorageAdminServiceName = "quicbaas.ObjectStorageAdmin"

// isMCPObjectStorageAdminService reports whether service targets object
// storage administration. Its verbs are served on the node's derived tools
// (derived_services.go).
func isMCPObjectStorageAdminService(service string) bool {
	return service == objectStorageAdminServiceName
}
