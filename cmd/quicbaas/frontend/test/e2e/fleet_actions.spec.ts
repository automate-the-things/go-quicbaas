/**
 * fleet_actions.spec.ts
 *
 * Operational round-trip tests for the Fleet (#/fleet) and
 * FleetNodeDetailView (#/fleet/:id).
 *
 * The existing fleet_disable.spec.ts only asserts that the Disable / Remove
 * buttons are VISIBLE.  This spec goes further: it seeds a real agent via
 * REST, exercises the Disable → Enable cycle through the browser UI,
 * waits for the server round-trip response, and asserts the status actually
 * flips.  It also exercises Remove on a throwaway seeded agent and asserts
 * the agent disappears from the fleet.
 *
 * GATING: agent register (POST /api/v1/fleet) and remove
 * (DELETE /api/v1/fleet/{id}) are control-plane ops that work
 * WITHOUT an ACP backend.  Disable and Enable are routed through the REST
 * TypeScript SDK, which sends:
 *
 *   POST /api/v1/fleet/{id}/disable   (sdk/typescript/src/rest.ts)
 *   POST /api/v1/fleet/{id}/enable    (sdk/typescript/src/rest.ts)
 *
 * The server registers these handlers inside the /orchestrator subrouter at
 * /api/v1/fleet/{nodeID}/disable|enable, matching the SDK path.
 * (Fixed in pkg/api/rest/handlers_orchestrator.go; old /api/v1/agents/... routes
 * were removed from server.go.)
 *
 * Selectors verified against:
 *   src/components/orchestrator/FleetList.svelte  (card: aria-label)
 *   src/views/orchestrator/FleetNodeDetailView.svelte  (buttons, dialogs, badge)
 *   src/components/core/StatusBadge.svelte         (badge class mapping)
 *
 * REST endpoints verified against:
 *   pkg/api/rest/handlers_orchestrator.go — RegisterFleetNode (line 1138), RemoveFleetNode (line 1252)
 *   pkg/api/rest/handlers_fleet_admin.go  — DisableFleetNode (line 66), EnableFleetNode (line 104)
 *   sdk/typescript/src/rest.ts            — disableFleetNode (line 641), enableFleetNode (line 650)
 *
 * Run:
 *   cd frontend && QUICBAAS_UI_URL=https://localhost:18080/ui/ \
 *     NODE_EXTRA_CA_CERTS=/tmp/quicbaas-chrometest-data/certs/ca-chain.crt \
 *     npx playwright test test/e2e/fleet_actions.spec.ts
 */

import { test, expect } from '@playwright/test';
import { FACTORY_STORAGE_STATE } from './fixtures/auth.ts';
import { seedAgent, removeSeededAgent } from './fixtures/fleet_seed.ts';
import type { SeededAgent } from './fixtures/fleet_seed.ts';

test.use({ ignoreHTTPSErrors: true });

test.describe('Fleet — operational disable / enable / remove round-trips', () => {
  // Fleet permissions are tenant-scoped: run as the factory tenant's admin.
  test.use({ storageState: FACTORY_STORAGE_STATE });

  // Serial execution: each test builds on the previous one.
  test.describe.configure({ mode: 'serial' });

  // Agents seeded before the suite and cleaned up after.
  let primaryAgent: SeededAgent;   // used for Disable → Enable cycle
  let disposableAgent: SeededAgent; // used for the Remove test; deleted by the test itself

  // -------------------------------------------------------------------------
  // Setup / teardown
  // -------------------------------------------------------------------------

  test.beforeAll(async () => {
    // Seed two agents via the orchestrator REST API (bearer token, no mTLS).
    // POST /api/v1/fleet → 201 { agent: { id, name, ... } }
    primaryAgent = await seedAgent('e2e-primary');
    disposableAgent = await seedAgent('e2e-disposable');
  });

  test.afterAll(async () => {
    // Best-effort cleanup.  Both agents may have already been removed by a
    // test step; removeSeededAgent swallows 404 errors silently.
    await removeSeededAgent(primaryAgent.id);
    await removeSeededAgent(disposableAgent.id);
  });

  // -------------------------------------------------------------------------
  // Navigation helpers
  // -------------------------------------------------------------------------

  /**
   * Navigate to the fleet view and wait for the URL to settle.
   *
   * Why no waitForResponse: refreshFleet() is called from MainApp's $effect
   * on initial app mount (MainApp.svelte line 259).  By the time
   * page.goto('/ui/', { waitUntil: 'networkidle' }) resolves, the GET
   * /api/v1/fleet response has already been received and
   * fleetStore.agents is populated.  FleetList does NOT issue a second GET
   * on route navigation — it renders directly from the pre-populated store.
   * Registering a waitForResponse after networkidle and expecting it to fire
   * on fleet navigation therefore always times out.
   *
   * Individual tests that need the grid populated use toBeVisible({ timeout })
   * which is sufficient because the store is already hydrated.
   *
   * Endpoint: GET /api/v1/fleet?tenant_id=<factory tenant>
   *   → HandleOrchestratorListAgents (handlers_orchestrator.go line 1190)
   */
  async function goToFleet(page: Parameters<Parameters<typeof test>[1]>[0]): Promise<void> {
    await page.goto('/ui/', { waitUntil: 'networkidle' });
    await page.locator('aside nav button', { hasText: 'Fleet' }).first().click();
    await expect(page).toHaveURL(/#\/fleet/);
  }

  /**
   * Navigate to a specific agent's detail page via its fleet card.
   *
   * The card aria-label is "View details for fleet node {agent.name}" — verified
   * in FleetList.svelte line 281.
   */
  async function goToAgentDetail(
    page: Parameters<Parameters<typeof test>[1]>[0],
    agent: SeededAgent,
  ): Promise<void> {
    await goToFleet(page);
    // Locate the specific card for our seeded agent.
    const card = page.locator(`[role="button"][aria-label="View details for fleet node ${agent.name}"]`);
    await expect(card).toBeVisible({ timeout: 15_000 });
    await card.click();
    await expect(page).toHaveURL(new RegExp(`#/fleet/${agent.id}`), { timeout: 5_000 });
    // Wait for FleetNodeDetailView to resolve the agent from the store.
    await expect(page.locator('h1', { hasText: agent.name })).toBeVisible({ timeout: 10_000 });
  }

  // -------------------------------------------------------------------------
  // Tests
  // -------------------------------------------------------------------------

  test('1. Seeded agents appear as cards in the fleet grid', async ({ page }) => {
    await goToFleet(page);

    // Both seeded agents must be present.  FleetList.svelte renders each
    // registration as a card with role="button" and a descriptive aria-label.
    const primaryCard = page.locator(
      `[role="button"][aria-label="View details for fleet node ${primaryAgent.name}"]`,
    );
    const disposableCard = page.locator(
      `[role="button"][aria-label="View details for fleet node ${disposableAgent.name}"]`,
    );
    await expect(primaryCard).toBeVisible({ timeout: 15_000 });
    await expect(disposableCard).toBeVisible({ timeout: 5_000 });
  });

  test('2. Agent detail page renders identity and action buttons', async ({ page }) => {
    await goToAgentDetail(page, primaryAgent);

    // Identity section must show the backend badge — verified in
    // FleetNodeDetailView.svelte line 304: <div class="badge badge-sm badge-primary ...">
    await expect(page.locator('.badge-primary').first()).toBeVisible({ timeout: 5_000 });

    // Action buttons must be present — verified in FleetNodeDetailView.svelte lines 281–294.
    // The Disable button label toggles: "Disable fleet node" when active, "Enable fleet node" when disabled.
    await expect(
      page.locator('button[aria-label="Disable fleet node"]').or(
        page.locator('button[aria-label="Enable fleet node"]'),
      ).first(),
    ).toBeVisible({ timeout: 5_000 });
    await expect(page.locator('button[aria-label="Remove fleet node"]').first()).toBeVisible();
  });

  test('3. Disable: confirm dialog appears and POST returns 2xx, status flips to disabled', async ({ page }) => {

    await goToAgentDetail(page, primaryAgent);

    // The agent was freshly registered so it starts as NOT disabled.
    // The button should read "Disable fleet node".
    const disableBtn = page.locator('button[aria-label="Disable fleet node"]');
    await expect(disableBtn).toBeVisible({ timeout: 10_000 });

    // Click "Disable fleet node" — this opens the confirmation dialog.
    await disableBtn.click();

    // Confirm dialog appears — aria-label="Confirm disable fleet node"
    // (FleetNodeDetailView.svelte line 202, derived from !isDisabled case).
    const dialog = page.locator('dialog[aria-label="Confirm disable fleet node"]');
    await expect(dialog).toBeVisible({ timeout: 5_000 });
    await expect(dialog.locator('h3', { hasText: 'Disable fleet node?' })).toBeVisible();

    // Capture the disable HTTP response BEFORE clicking the action button.
    // SDK sends: POST /api/v1/fleet/{id}/disable
    const disableResponsePromise = page.waitForResponse(
      (resp) =>
        resp.url().includes(`/api/v1/fleet/${primaryAgent.id}/disable?`) &&
        resp.request().method() === 'POST',
      { timeout: 10_000 },
    );

    // Click the "Disable" action button inside the dialog.
    // Verified: FleetNodeDetailView.svelte line 228-235 — btn-warning class, text "Disable"
    await dialog.locator('button', { hasText: 'Disable' }).click();

    const disableResp = await disableResponsePromise;

    expect(
      disableResp.status(),
      `Disable POST returned ${disableResp.status()} — expected 2xx.`,
    ).toBeLessThan(300);

    // The dialog must close.
    await expect(dialog).not.toBeVisible({ timeout: 5_000 });

    // After refreshFleet() completes, the status badge must show "disabled".
    // StatusBadge (.status-badge) carries its tone as data-variant; statusVariant("disabled")
    // === "error" in FleetNodeDetailView.svelte.
    await expect(
      page.locator('.status-badge[data-variant="error"]', { hasText: 'disabled' }).first(),
    ).toBeVisible({ timeout: 10_000 });

    // The Disable button must now show "Enable fleet node" (isDisabled=true toggles label).
    // Verified: FleetNodeDetailView.svelte line 283.
    await expect(page.locator('button[aria-label="Enable fleet node"]')).toBeVisible({
      timeout: 5_000,
    });
  });

  test('4. Enable: confirm dialog appears and POST returns 2xx, status flips back', async ({ page }) => {
    // Navigate to the same primary agent; it should be in "disabled" state
    // after test 3 succeeds.
    await goToAgentDetail(page, primaryAgent);

    // If the agent is disabled (test 3 passed), we expect the "Enable fleet node" button.
    // If the bug persists the agent is still active and we get "Disable fleet node".
    const enableBtn = page.locator('button[aria-label="Enable fleet node"]');
    await expect(
      enableBtn,
      'Expected "Enable fleet node" button — this fails if the Disable test (3) did not succeed ' +
      'due to the routing bug (app_bug_disable_enable_routing)',
    ).toBeVisible({ timeout: 10_000 });

    // Click "Enable fleet node" — opens the enable confirmation dialog.
    await enableBtn.click();

    // Confirm dialog appears — aria-label="Confirm enable fleet node"
    // (FleetNodeDetailView.svelte line 202, derived from isDisabled=true case).
    const dialog = page.locator('dialog[aria-label="Confirm enable fleet node"]');
    await expect(dialog).toBeVisible({ timeout: 5_000 });
    await expect(dialog.locator('h3', { hasText: 'Re-enable fleet node?' })).toBeVisible();

    // Capture the enable HTTP response.
    // SDK sends: POST /api/v1/fleet/{id}/enable
    const enableResponsePromise = page.waitForResponse(
      (resp) =>
        resp.url().includes(`/api/v1/fleet/${primaryAgent.id}/enable?`) &&
        resp.request().method() === 'POST',
      { timeout: 10_000 },
    );

    // Click the "Enable" action button inside the dialog.
    // Verified: FleetNodeDetailView.svelte line 228-235 — btn-success class, text "Enable"
    await dialog.locator('button', { hasText: 'Enable' }).click();

    const enableResp = await enableResponsePromise;

    expect(
      enableResp.status(),
      `Enable POST returned ${enableResp.status()} — expected 2xx.`,
    ).toBeLessThan(300);

    // Dialog must close.
    await expect(dialog).not.toBeVisible({ timeout: 5_000 });

    // Status badge must no longer show "disabled" — the agent is active again.
    // The badge for a running/idle/registered agent uses badge-success or badge-info.
    await expect(
      page.locator('.status-badge[data-variant="error"]', { hasText: 'disabled' }),
    ).toHaveCount(0, { timeout: 10_000 });

    // The button must have reverted to "Disable fleet node".
    await expect(page.locator('button[aria-label="Disable fleet node"]')).toBeVisible({
      timeout: 5_000,
    });
  });

  test('5. Remove: DELETE returns 2xx, agent disappears from fleet and afterAll cleanup is no-op', async ({ page }) => {
    // The Remove action on FleetNodeDetailView posts to:
    //   DELETE /api/v1/fleet/{id}?tenant_id=<factory tenant>
    //   → HandleOrchestratorRemoveAgent (handlers_orchestrator.go line 1252)
    // The SDK path is correct: fetchJSON('/agents/{id}?...', DELETE) → /api/v1/fleet/{id}.

    await goToAgentDetail(page, disposableAgent);

    // Click "Remove agent" — opens the removal confirmation dialog.
    // Verified: FleetNodeDetailView.svelte line 290.
    const removeBtn = page.locator('button[aria-label="Remove fleet node"]');
    await expect(removeBtn).toBeVisible({ timeout: 10_000 });
    await removeBtn.click();

    // Confirm dialog appears — aria-label="Confirm remove fleet node"
    // Verified: FleetNodeDetailView.svelte line 163.
    const dialog = page.locator('dialog[aria-label="Confirm remove fleet node"]');
    await expect(dialog).toBeVisible({ timeout: 5_000 });
    await expect(dialog.locator('h3', { hasText: 'Remove fleet node?' })).toBeVisible();

    // Capture the remove HTTP response before confirming.
    // Exact URL: DELETE /api/v1/fleet/{disposableAgent.id}?tenant_id=<factory tenant>
    const removeResponsePromise = page.waitForResponse(
      (resp) =>
        resp.url().includes(`/api/v1/fleet/${disposableAgent.id}`) &&
        resp.request().method() === 'DELETE',
      { timeout: 10_000 },
    );

    // Click "Remove" in the dialog.
    // Verified: FleetNodeDetailView.svelte line 187 — class btn-error, text "Remove"
    await dialog.locator('button.btn-error', { hasText: 'Remove' }).click();

    const removeResp = await removeResponsePromise;

    expect(
      removeResp.status(),
      `Remove DELETE returned ${removeResp.status()} — expected 2xx`,
    ).toBeLessThan(300);

    // After removal, FleetNodeDetailView calls routeFleet() which navigates back to #/fleet.
    // Verified: FleetNodeDetailView.svelte line 119.
    await expect(page).toHaveURL(/#\/fleet/, { timeout: 10_000 });

    // The disposable agent's card must no longer be present in the grid.
    // Allow time for refreshFleet() to complete after navigation.
    const disposableCard = page.locator(
      `[role="button"][aria-label="View details for fleet node ${disposableAgent.name}"]`,
    );
    await expect(disposableCard).toHaveCount(0, { timeout: 15_000 });
  });
});
