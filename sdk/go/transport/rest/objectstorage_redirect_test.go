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

package rest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/objectstorage"
	sdkerrors "github.com/jeremyhahn/go-quicbaas/sdk/go/errors"
)

// An object request to an https server that redirects it to plaintext http
// is refused before the redirected hop is sent, though the request carries
// no credential: the object data and tenant would otherwise cross the
// network in the clear.
func TestObjectStorageRedirectToPlaintextIsRefused(t *testing.T) {
	plain := &credHeaderRecorder{}
	plainSrv := httptest.NewServer(plain)
	t.Cleanup(plainSrv.Close)
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plainSrv.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(tlsSrv.Close)

	for trName, tr := range credHeaderTransports(t, tlsSrv) {
		client := objectstorage.NewClient(tr)
		t.Run(trName+"/put", func(t *testing.T) {
			_, err := client.PutObject(context.Background(), &objectstorage.PutObjectRequest{
				Key: "docs:secret", Value: []byte("object data"), TenantID: "acme",
			})
			checkObjectPlaintextRefusal(t, err)
		})
		t.Run(trName+"/get", func(t *testing.T) {
			_, err := client.GetObject(context.Background(), &objectstorage.GetObjectRequest{Key: "docs:secret"})
			checkObjectPlaintextRefusal(t, err)
		})
	}
	if n := plain.hits.Load(); n != 0 {
		t.Fatalf("plaintext server received %d object requests, want 0", n)
	}
}

func checkObjectPlaintextRefusal(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("redirected object request succeeded, want a refusal")
	}
	if !sdkerrors.IsForbidden(err) || !strings.Contains(err.Error(), "object operations need https") {
		t.Fatalf("err = %v, want the object https refusal", err)
	}
}
