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

//go:build integration

package helpers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// signingKeysTimeout bounds one round of JWKS fetches, which run at the same
// time. It is a var so a test can shorten it.
var signingKeysTimeout = 5 * time.Second

// signingKeyPollInterval is the pause between two rounds of
// WaitForSigningKeyOnEveryNode.
const signingKeyPollInterval = 250 * time.Millisecond

// NodeSigningKeys is what one node publishes at /.well-known/jwks.json.
type NodeSigningKeys struct {
	// URL is the node's base URL.
	URL string

	// KIDs are the key IDs it publishes, its current key first.
	KIDs []string

	// Err is why the node's keys could not be fetched, nil when they were.
	Err error
}

// String is the node's line in an UnauthorizedError.
func (k NodeSigningKeys) String() string {
	if k.Err != nil {
		return k.URL + " signing keys: " + k.Err.Error()
	}
	return k.URL + " signing keys: [" + strings.Join(k.KIDs, " ") + "]"
}

// UnauthorizedError is a call answered 401, with the signing keys each node
// publishes: a node whose keys differ from its peers' refuses their tokens.
type UnauthorizedError struct {
	// Nodes holds one entry per node, in node order.
	Nodes []NodeSigningKeys

	// Cause is the refused call.
	Cause error
}

func (e *UnauthorizedError) Error() string {
	var b strings.Builder
	b.WriteString(e.Cause.Error())
	for _, n := range e.Nodes {
		b.WriteString("\n  " + n.String())
	}
	return b.String()
}

func (e *UnauthorizedError) Unwrap() error { return e.Cause }

// withSigningKeys returns err, the outcome of a call to baseURL. When the
// call was answered 401, the result wraps err and names the signing keys of
// every node of the integration cluster, or of baseURL alone when it is not
// one of them. Any other outcome is returned as it is and fetches nothing.
func withSigningKeys(ctx context.Context, baseURL string, err error) error {
	var status *AuthBadStatusError
	if !errors.As(err, &status) || status.Status != http.StatusUnauthorized {
		return err
	}
	baseURL = strings.TrimRight(baseURL, "/")
	urls := nodeBaseURLs()
	if !slices.Contains(urls, baseURL) {
		urls = []string{baseURL}
	}

	// The call may have used up its deadline; the fetches have their own.
	return &UnauthorizedError{Nodes: fetchSigningKeys(context.WithoutCancel(ctx), urls), Cause: err}
}

// SigningKeyNotEverywhereError is a signing key that a node of the integration
// cluster does not publish.
type SigningKeyNotEverywhereError struct {
	// KID is the awaited key.
	KID string

	// Waited is how long the nodes had to publish it.
	Waited time.Duration

	// Nodes is what every node published last, in node order.
	Nodes []NodeSigningKeys
}

func (e *SigningKeyNotEverywhereError) Error() string {
	var b strings.Builder
	b.WriteString("signing key " + e.KID + " is not published by every node after " + e.Waited.String())
	for _, n := range e.Nodes {
		b.WriteString("\n  " + n.String())
	}
	return b.String()
}

// WaitForSigningKeyOnEveryNode waits until every node of the integration
// cluster publishes the signing key kid. It starts no round of fetches later
// than limit, and returns a SigningKeyNotEverywhereError with the keys of each
// node when the last round still missed the key on one of them.
func WaitForSigningKeyOnEveryNode(ctx context.Context, kid string, limit time.Duration) error {
	urls := nodeBaseURLs()
	start := time.Now()
	for {
		nodes := fetchSigningKeys(ctx, urls)
		if !slices.ContainsFunc(nodes, func(n NodeSigningKeys) bool { return !slices.Contains(n.KIDs, kid) }) {
			return nil
		}
		waited := time.Since(start)
		if ctx.Err() != nil || waited+signingKeyPollInterval > limit {
			return &SigningKeyNotEverywhereError{KID: kid, Waited: waited.Round(time.Millisecond), Nodes: nodes}
		}
		time.Sleep(signingKeyPollInterval)
	}
}

// nodeBaseURLs returns the base URL of every node of the integration cluster,
// without a trailing slash.
func nodeBaseURLs() []string {
	urls := GetRESTEndpoints()
	for i := range urls {
		urls[i] = strings.TrimRight(urls[i], "/")
	}
	return urls
}

// fetchSigningKeys returns what each node of urls publishes, in the order of
// urls. It asks them at the same time, for signingKeysTimeout at most.
func fetchSigningKeys(ctx context.Context, urls []string) []NodeSigningKeys {
	ctx, cancel := context.WithTimeout(ctx, signingKeysTimeout)
	defer cancel()
	nodes := make([]NodeSigningKeys, len(urls))
	var wg sync.WaitGroup
	for i, u := range urls {
		wg.Add(1)
		go func() {
			defer wg.Done()
			kids, err := publishedKIDs(ctx, u)
			nodes[i] = NodeSigningKeys{URL: u, KIDs: kids, Err: err}
		}()
	}
	wg.Wait()
	return nodes
}

// publishedKIDs returns the key IDs of the JWKS the node at baseURL publishes.
func publishedKIDs(ctx context.Context, baseURL string) ([]string, error) {
	endpoint := baseURL + "/.well-known/jwks.json"
	body, err := getJSON(ctx, endpoint, "")
	if err != nil {
		return nil, err
	}
	var jwks struct {
		Keys []struct {
			KID string `json:"kid"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(body, &jwks); err != nil {
		return nil, &AuthError{Op: "decode JWKS", URL: endpoint, Cause: err}
	}
	kids := make([]string, len(jwks.Keys))
	for i, k := range jwks.Keys {
		kids[i] = k.KID
	}
	return kids, nil
}
