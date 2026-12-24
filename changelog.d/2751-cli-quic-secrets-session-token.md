### Fixed

- The CLI's secrets commands over QUIC now send the stored session token, as the other transports do. The REST client refuses to send its token over plaintext HTTP or across a redirect to another host.
