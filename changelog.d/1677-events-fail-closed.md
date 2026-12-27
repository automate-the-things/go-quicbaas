### Fixed

- A fleet node's event stream speaks TLS 1.3 only. The node refuses to start when the stream's certificate, key or CA file is missing, empty or does not parse, and a control plane without TLS 1.3 is refused with an error that names it (#1677).
