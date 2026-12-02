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

//go:build quicbaas_amqp && quicbaas_mqtt

package subprotocol

import (
	"context"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// TestAMQPBrokerSurvivesMQTTClientWithSameID connects and disconnects an MQTT
// client whose client identifier equals the AMQP broker's hub client ID on a
// hub shared by both protocols. The AMQP queue must still receive what is
// published to it afterwards.
func TestAMQPBrokerSurvivesMQTTClientWithSameID(t *testing.T) {
	hub := NewInMemoryPubSubHub()
	q := &amqpQueueTest{t: t, h: NewAMQPHandler(hub), session: newGrantedSession("amqp", "amqp", nil)}
	state, _ := q.newState()
	q.declare(state, "q")

	mqtt := NewMQTTHandler(hub)
	conn, done := serveOneConnection(t, "mqtt", mqtt.HandleConnection)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageBinary, buildMQTTConnectPacket(amqpBrokerClientID, 4)); err != nil {
		t.Fatalf("Write CONNECT failed: %v", err)
	}
	if _, _, err := conn.Read(ctx); err != nil {
		t.Fatalf("Read CONNACK failed: %v", err)
	}
	closeAndAwaitHandler(t, conn, done)

	hub.Publish("q", []byte("after-mqtt"), 0, false)
	body, ok := q.get(state, "q")
	if !ok || string(body) != "after-mqtt" {
		t.Fatalf("Basic.Get after an MQTT client with the broker's ID left: body=%q ok=%v, want %q", body, ok, "after-mqtt")
	}
}
