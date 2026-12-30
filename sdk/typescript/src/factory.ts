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

import type {
  BarrierClient,
  BootstrapClient,
  CeremonyClient,
  Client,
} from './interfaces.js';
import type { ClientConfig, Transport } from './types.js';

// WailsWindow extends the browser Window with the Wails runtime and Go bindings.
// Wails injects window.go and window.runtime at startup in desktop mode.
declare global {
  interface Window {
    go?: Record<string, Record<string, unknown>>;
    runtime?: {
      EventsOn(
        event: string,
        callback: (...args: unknown[]) => void,
      ): () => void;
      EventsOff(event: string): void;
    };
  }
}

// isWailsRuntime returns true when running inside a Wails desktop application.
// Wails injects window.go before any JS executes, so this check is synchronous.
export function isWailsRuntime(): boolean {
  return (
    typeof window !== 'undefined' &&
    typeof window.go !== 'undefined' &&
    window.go !== null
  );
}

// isDesktop is a semantic alias for isWailsRuntime.
export function isDesktop(): boolean {
  return isWailsRuntime();
}

// detectTransport returns the best transport for the current runtime environment.
// Callers may override the detection by passing config.transport explicitly.
function detectTransport(): Transport {
  if (isWailsRuntime()) return 'wails';
  // When running in a browser context default to REST over fetch().
  if (typeof window !== 'undefined') return 'rest';
  // Node.js / Deno / server context — REST is the safe default.
  return 'rest';
}

// resolveBaseURL returns the effective base URL from the config.
// The canonical field is baseURL; baseUrl is supported for backwards compat.
function resolveBaseURL(config: ClientConfig): string {
  return config.baseURL ?? config.baseUrl ?? '';
}

// createClient constructs a Client for the selected (or auto-detected) transport.
// Dynamic imports ensure that code for unused transports is never bundled into
// the environment that does not need it.
//
// Transport support matrix:
//   rest     — every family, over fetch() and Server-Sent Events.
//   wails    — the families the desktop app binds in Go (connection,
//              orchestrator, auth and ssh, each with some verbs refused); every
//              other family rejects with TransportNotSupportedError.
//   mcp      — orchestrator, projects, sdlc, accounts, prompts, barrier and
//              ceremony call the server's MCP tools; connection and auth reject
//              with McpNotImplementedError, every other family with
//              TransportNotSupportedError.
//   grpc-web — refuses every call to the daemon: the server has no gRPC-Web
//              endpoint (see grpc_web.ts).
//   unix     — refuses every call to the daemon: the server's Unix listener
//              serves native gRPC, which this SDK does not speak (see unix.ts).
//   quic     — refuses every call to the daemon: the server's QUIC listener
//              speaks a frame protocol this SDK does not implement (see quic.ts).
export async function createClient(config: ClientConfig = {}): Promise<Client> {
  const transport = config.transport ?? detectTransport();

  switch (transport) {
    case 'wails': {
      const { WailsClient } = await import('./wails.js');
      return new WailsClient();
    }
    case 'rest': {
      const { RestClient } = await import('./rest.js');
      return new RestClient(resolveBaseURL(config), config);
    }
    case 'grpc-web': {
      const { GrpcWebClient } = await import('./grpc_web.js');
      return new GrpcWebClient(resolveBaseURL(config), config);
    }
    case 'unix': {
      const { UnixClient } = await import('./unix.js');
      return new UnixClient(config.unix?.socketPath ?? '', config);
    }
    case 'mcp': {
      const { McpClient } = await import('./mcp.js');
      return new McpClient(config.mcp?.endpoint ?? '', config);
    }
    case 'quic': {
      const { QuicClient } = await import('./quic.js');
      return new QuicClient(config.quic?.endpoint ?? '', config);
    }
    default: {
      // TypeScript exhaustiveness guard — transport is typed so this path
      // can only be hit if the runtime receives an unrecognised string.
      const _exhaustive: never = transport;
      throw new Error(`Unknown transport: ${String(_exhaustive)}`);
    }
  }
}

// getClient is the legacy two-transport factory kept for backwards compatibility.
// New code should call createClient with an explicit ClientConfig.
export async function getClient(config?: ClientConfig): Promise<Client> {
  return createClient(config ?? {});
}

// resolveSubClientConfig merges the transport into a ClientConfig and returns
// the effective configuration used by the convenience factories below.
function resolveSubClientConfig(
  transport: Transport | undefined,
  config: ClientConfig | undefined,
): ClientConfig {
  const merged: ClientConfig = { ...(config ?? {}) };
  if (transport !== undefined) {
    merged.transport = transport;
  }
  return merged;
}

// createBarrierClient returns the BarrierClient sub-surface for the requested
// transport. REST and MCP serve it. On every other transport each verb rejects:
// with GrpcWebNotImplementedError on gRPC-Web, QuicNotImplementedError on QUIC,
// and TransportNotSupportedError on Unix and Wails. There is no fallback to
// REST: when a Wails runtime is detected and no transport is given, the client
// is the Wails one, so a desktop caller passes 'rest' to reach the barrier.
export async function createBarrierClient(
  transport?: Transport,
  config?: ClientConfig,
): Promise<BarrierClient> {
  const client = await createClient(resolveSubClientConfig(transport, config));
  return client.barrier;
}

// createCeremonyClient returns the CeremonyClient sub-surface for the requested
// transport. See createBarrierClient for the support matrix.
export async function createCeremonyClient(
  transport?: Transport,
  config?: ClientConfig,
): Promise<CeremonyClient> {
  const client = await createClient(resolveSubClientConfig(transport, config));
  return client.ceremony;
}

// createBootstrapClient returns the REST BootstrapClient. Trust bootstrap is a
// client-side pre-trust fetch served over REST only (POST
// /api/v1/bootstrap/{auto,dane,noise,spki}), so it takes no transport.
export async function createBootstrapClient(config: ClientConfig = {}): Promise<BootstrapClient> {
  const { RestBootstrapClient } = await import('./rest.js');
  return new RestBootstrapClient(resolveBaseURL(config), config);
}
