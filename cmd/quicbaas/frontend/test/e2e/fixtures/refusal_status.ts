/**
 * fixtures/refusal_status.ts
 *
 * The check behind `expectDaemonRefusal` (fixtures/refusal.ts), kept free of
 * imports so the vitest unit test can load it without Playwright.
 *
 * A refusal counts only when the daemon answers one of the endpoint's own
 * (status, error message) pairs: the exact answer its handler gives when the
 * subsystem is absent. Any other answer (a 400 from a client serialization
 * bug, a 401, a 404 from a wrong path, the right status from another handler
 * or a proxy with another message) is a failure, not a refusal.
 */

// ExpectedRefusal lists the (status, message) pairs an endpoint answers when
// its subsystem is absent; `message` matches the JSON body's `error` text.
export type ExpectedRefusal = readonly { status: number; message: RegExp }[];

// POST /api/v1/agent-accounts without an account service.
export const ACCOUNTS_UNAVAILABLE: ExpectedRefusal = [
  { status: 503, message: /^account service unavailable$/ },
];

// POST /api/v1/messaging/channels and /messaging/publish/{channel} without a
// notification service.
export const MESSAGING_UNAVAILABLE: ExpectedRefusal = [
  { status: 501, message: /^messaging notification service is not configured$/ },
];

// PUT /api/v1/objects/{key} without object storage.
export const OBJECTS_UNAVAILABLE: ExpectedRefusal = [
  { status: 503, message: /^object storage service not available$/ },
];

// POST /api/v1/scheduler/jobs without a scheduler.
export const SCHEDULER_UNAVAILABLE: ExpectedRefusal = [
  { status: 500, message: /^scheduler service not available$/ },
];

// POST /api/v1/orchestrator/tasks and /tasks/{id}/claim without an
// orchestrator.
export const ORCHESTRATOR_UNAVAILABLE: ExpectedRefusal = [
  { status: 503, message: /^orchestrator service not available$/ },
];

// POST /api/v1/timeseries/write: 501 when the daemon was built without the
// timeseries tag, 500 when it was built with it but has no service.
export const TIMESERIES_UNAVAILABLE: ExpectedRefusal = [
  { status: 501, message: /^timeseries support not compiled - build with -tags timeseries$/ },
  { status: 500, message: /^timeseries service not available$/ },
];

// POST /api/v1/vector/namespaces and /namespaces/{ns}/search/similar without
// a vector service.
export const VECTOR_UNAVAILABLE: ExpectedRefusal = [
  { status: 503, message: /^vector service not available$/ },
];

// checkRefusal throws unless some pair in `expected` matches both `status`
// and `message`; an empty `expected` list throws too, since nothing can then
// count as a refusal.
export function checkRefusal(what: string, status: number, message: string, expected: ExpectedRefusal): void {
  if (expected.some((p) => p.status === status && p.message.test(message))) {
    return;
  }
  const pairs = expected.map((p) => `${p.status} ${p.message}`).join(', ');
  throw new Error(
    `${what} answered ${status} ${JSON.stringify(message)}, which is not an expected refusal (expected one of [${pairs}])`,
  );
}
