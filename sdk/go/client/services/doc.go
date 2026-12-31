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

// Package services is the service plane client. A service is a signed
// manifest; the client drives it through the seven lifecycle verbs (deploy,
// redeploy, undeploy, start, stop, resume, restart). A job is a signed job
// manifest the client deploys, undeploys, gets and lists. Every call works on
// every transport, scoped to the caller's authenticated tenant.
//
//	compute := sdk.(quicbaas.ComputeProvider).Compute()
//	rec, err := compute.Services().Deploy(ctx, signed)
package services
