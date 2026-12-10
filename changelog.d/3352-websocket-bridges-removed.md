### Removed

- **The WebSocket messaging bridges: `pkg/api/websocket`, its MQTT, AMQP and
  STOMP subprotocols, and the `quicbaas_mqtt`, `quicbaas_amqp` and
  `quicbaas_stomp` build tags with the `WITH_MQTT`, `WITH_AMQP` and
  `WITH_STOMP` make variables (#3352).**
  The package was mounted on no listener. The bridges move to a separate
  plugin module; a build that set the tags or variables now selects nothing.
  The `github.com/mochi-mqtt/server/v2` requirement went with the bridges.
