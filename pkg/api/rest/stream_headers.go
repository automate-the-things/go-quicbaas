//go:build rest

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

package rest

import "net/http"

const (
	// sseContentType is the media type of a Server-Sent Events stream.
	sseContentType = "text/event-stream"

	// ndjsonContentType is the media type of a newline-delimited JSON stream.
	ndjsonContentType = "application/x-ndjson"
)

// setStreamingResponseHeaders sets the headers that every long-lived
// streaming response (SSE or NDJSON) carries. Call it before the status line
// is written.
//
// It sets no connection-specific header field, such as Connection:
// keep-alive, and it must never set one. The router is served over HTTP/1.1,
// HTTP/2 and HTTP/3:
//   - HTTP/1.1 connections are persistent by default, and net/http manages
//     them itself.
//   - HTTP/2 (RFC 9113 section 8.2.2) and HTTP/3 (RFC 9114 section 4.2)
//     forbid these fields.
//
// net/http's HTTP/2 server drops a Connection header without telling anyone.
// quic-go's HTTP/3 server sends the header map exactly as the handler built
// it. quic-go's HTTP/3 client then rejects the response as malformed before
// the caller reads a byte. Every stream served over QUIC therefore failed to
// open, and a reconnecting client retried until its budget ran out.
func setStreamingResponseHeaders(h http.Header, contentType string) {
	h.Set("Content-Type", contentType)
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no") // disable proxy buffering
}
