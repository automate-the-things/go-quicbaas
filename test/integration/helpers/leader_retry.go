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

package helpers

import (
	"encoding/json"
	"io"
	"net/http"
)

// IsLeaderNotAvailable reports whether a response is the server's retryable
// answer to a qrdb leader election: a 503 whose JSON body carries the code
// leader_not_available. Any other 503 is not.
func IsLeaderNotAvailable(status int, body []byte) bool {
	if status != http.StatusServiceUnavailable {
		return false
	}
	var envelope struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return false
	}
	return envelope.Code == "leader_not_available"
}

// DoWithLeaderRetry sends the request newReq builds and, while the answer is
// leader_not_available, calls wait and sends a freshly built request again,
// at most retries times. It returns the last answer's status and body and
// the number of requests sent. A transport or build error returns at once.
func DoWithLeaderRetry(client *http.Client, newReq func() (*http.Request, error), retries int, wait func()) (status int, body []byte, attempts int, err error) {
	for {
		req, err := newReq()
		if err != nil {
			return 0, nil, attempts, err
		}
		attempts++
		resp, err := client.Do(req)
		if err != nil {
			return 0, nil, attempts, err
		}
		body, err = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			return resp.StatusCode, nil, attempts, err
		}
		status = resp.StatusCode
		if attempts > retries || !IsLeaderNotAvailable(status, body) {
			return status, body, attempts, nil
		}
		wait()
	}
}
