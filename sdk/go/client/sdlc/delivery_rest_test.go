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

package sdlc_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jeremyhahn/go-quicbaas/sdk/go/client/sdlc"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport"
	"github.com/jeremyhahn/go-quicbaas/sdk/go/transport/rest"
)

// The client keeps the granted review rounds the daemon's JSON carries.
func TestClient_DeliveryOverRESTCarriesTheReviewRoundBonus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/sdlc/tasks/task-1/delivery" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"task_id":"task-1","attempt":1,"branch":"b","review_round_bonus":4}`))
	}))
	defer server.Close()
	tr, err := rest.New(&transport.Config{Address: server.URL}, rest.WithInsecurePlaintextCredentials())
	if err != nil {
		t.Fatalf("rest.New: %v", err)
	}
	defer func() { _ = tr.Close() }()

	delivery, err := sdlc.NewClient(tr).Delivery(context.Background(), "tenant-a", "task-1")
	if err != nil {
		t.Fatalf("Delivery: %v", err)
	}
	if delivery.ReviewRoundBonus != 4 {
		t.Errorf("review round bonus = %d, want 4", delivery.ReviewRoundBonus)
	}
}
