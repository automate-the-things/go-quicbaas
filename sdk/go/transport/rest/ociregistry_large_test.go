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

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/images"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/internal/registrytest"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
)

// TestOCIRegistryHandler_LayerAboveExchangeCap pushes and pulls a 12 MiB
// layer through the REST transport's exchange, each request and response
// under images.ExchangeMaxBody.
func TestOCIRegistryHandler_LayerAboveExchangeCap(t *testing.T) {
	reg := registrytest.New(images.ExchangeMaxBody)
	srv := httptest.NewServer(reg)
	defer srv.Close()

	tr, err := New(&transport.Config{Address: srv.URL, MaxRetries: 0})
	require.NoError(t, err)
	c, err := images.NewClient(images.ExchangeBaseURL,
		images.WithHTTPClient(&http.Client{Transport: images.NewExchangeRoundTripper(tr)}))
	require.NoError(t, err)

	layer := bytes.Repeat([]byte("layer-bytes-"), 12<<20/12)
	ctx := context.Background()
	digest, err := c.PushBlob(ctx, "team/app", layer)
	require.NoError(t, err)
	got, err := c.GetBlob(ctx, "team/app", digest)
	require.NoError(t, err)
	require.True(t, bytes.Equal(got, layer), "pulled layer differs")

	maxReq, maxResp, patches, ranged := reg.Stats()
	require.LessOrEqual(t, maxReq, images.ExchangeMaxBody)
	require.LessOrEqual(t, maxResp, images.ExchangeMaxBody)
	require.GreaterOrEqual(t, patches, 2)
	require.GreaterOrEqual(t, ranged, 2)
}
