// The SDK never hands out a null family: on a transport that does not carry
// a family, every verb of the family rejects with a typed refusal
// (TransportNotSupportedError, or GrpcWebNotImplementedError on gRPC-Web).
// A console view reads that refusal as "not available over this connection".

import { TransportNotSupportedError, GrpcWebNotImplementedError } from '@quicbaas/sdk';

/** True when err is the SDK's typed refusal of a family or verb the transport does not carry. */
export function isTransportRefusal(err: unknown): boolean {
  return err instanceof TransportNotSupportedError || err instanceof GrpcWebNotImplementedError;
}
