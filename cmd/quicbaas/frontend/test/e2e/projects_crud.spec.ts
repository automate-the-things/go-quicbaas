/**
 * projects_crud.spec.ts
 *
 * Operational tests for Orchestrator > Projects (#/projects) against a real
 * daemon. Nothing is mocked; seeding checks and cleanup go through the REST API.
 *
 * Tests (run serially; state builds across tests):
 *  1. Create — "New Project" opens the create dialog; a name and description
 *     save a project, the dialog closes, the card shows the description, and
 *     the daemon lists exactly one project of that name, not parked.
 *  2. Search — the name narrows the count to "1 of N projects"; an unknown
 *     name shows the no-match panel; clearing the search shows the card again.
 *  3. Edit — the edit dialog is prefilled with the description; Save stores
 *     the new description in the card and in the daemon.
 *  4. Park / Resume — Park shows the "parked" badge and a Resume button and
 *     the daemon reports parked; Resume removes the badge and the daemon
 *     reports not parked.
 *  5. Delete — the confirm dialog names the project; its "Delete" removes the
 *     card and the daemon no longer lists the project.
 *
 * Verified selectors (cmd/quicbaas/frontend/src/views/orchestrator/ProjectsView.svelte):
 *  - Load:              .skeleton while loading               (lines 830-835)
 *  - Load error:        .alert.alert-error "Failed to load projects:" (lines 823-827)
 *  - Refresh button:    aria-label="Refresh projects"         (lines 802-818)
 *  - Create button:     aria-label="Create project" "New Project" (lines 802-818)
 *  - Search input:      data-testid="projects-search"         (lines 847-872)
 *  - Count:             data-testid="projects-count" "N of M projects" (lines 847-872)
 *  - No match:          data-testid="projects-no-match"       (lines 847-872)
 *  - Card:              div.card                              (line 880)
 *  - Name / description: span (line 900) / div (lines 925-927)
 *  - Parked badge:      .badge "parked"                       (lines 910-915)
 *  - Row buttons:       "Park project" / "Resume project" (944-964),
 *                       "Edit project" (967-973), "Delete project" (976-982)
 *  - Create dialog:     <dialog aria-label="Create project">  (lines 607-644)
 *                       #proj-name, #proj-desc, button "Create" (630-639)
 *  - Edit dialog:       <dialog aria-label="Edit project">    (lines 690-789)
 *                       heading "Edit Project — {name}" (697), #edit-proj-desc,
 *                       button "Save" (775-784)
 *  - Delete dialog:     aria-label="Confirm delete project" + "Delete" (lines 650-684)
 *
 * REST endpoints:
 *  GET    /api/v1/projects?tenant_id=system        → {projects: [...], total}
 *  PUT    /api/v1/projects/{id}?tenant_id=system   (sent by the view on edit, park, resume)
 *  DELETE /api/v1/projects/{id}?tenant_id=system
 *
 * Cleanup (afterAll) deletes every project named PROJECT_NAME.
 */

import { test, expect, type Page, type Locator } from '@playwright/test';
import { SYSTEM_TENANT_ID, serverBase, authFetch } from './fixtures/_http.ts';

test.use({ ignoreHTTPSErrors: true });

const TS = Date.now();
const PROJECT_NAME = `e2e-proj-crud-${TS}`;
const CREATED_DESC = `e2e created ${TS}`;
const EDITED_DESC = `e2e edited ${TS}`;
const LIST_URL = `${serverBase()}/api/v1/projects?tenant_id=${SYSTEM_TENANT_ID}`;

interface ProjectRow {
  id: string;
  name: string;
  description?: string;
  parked?: boolean;
}

async function listNamed(): Promise<ProjectRow[]> {
  const resp = await authFetch(LIST_URL);
  if (!resp.ok) {
    throw new Error(`GET /api/v1/projects answered ${resp.status}: ${await resp.text().catch(() => '')}`);
  }
  const body = (await resp.json()) as { projects?: ProjectRow[] };
  return (body.projects ?? []).filter((p) => p.name === PROJECT_NAME);
}

async function onlyProject(): Promise<ProjectRow> {
  const rows = await listNamed();
  expect(rows, `exactly one project named ${PROJECT_NAME}`).toHaveLength(1);
  return rows[0];
}

async function gotoProjects(page: Page): Promise<void> {
  await page.goto('./', { waitUntil: 'networkidle' });
  await page.evaluate(() => {
    window.location.hash = '#/projects';
  });
  await page.waitForLoadState('networkidle');
  await expect(page.getByRole('heading', { name: 'Projects' }).first()).toBeVisible({ timeout: 8_000 });
  await expect(page.locator('.skeleton')).toHaveCount(0, { timeout: 10_000 });
}

function projectCard(page: Page): Locator {
  return page.locator('div.card', { has: page.getByText(PROJECT_NAME, { exact: true }) });
}

test.describe.serial('Orchestrator > Projects — create, search, edit, park, resume, delete', () => {
  test.afterAll(async () => {
    try {
      for (const row of await listNamed()) {
        const del = await authFetch(
          `${serverBase()}/api/v1/projects/${encodeURIComponent(row.id)}?tenant_id=${SYSTEM_TENANT_ID}`,
          { method: 'DELETE' },
        );
        if (!del.ok && del.status !== 404) {
          console.warn(`afterAll: delete project ${row.id} answered ${del.status}`);
        }
      }
    } catch (err) {
      console.warn(`afterAll: project cleanup failed: ${String(err)}`);
    }
  });

  test('1. New Project saves a project the daemon then lists', async ({ page }) => {
    expect(await listNamed()).toHaveLength(0);
    await gotoProjects(page);

    await page.getByRole('button', { name: 'Create project' }).click();
    const dialog = page.locator('dialog[aria-label="Create project"]');
    await expect(dialog).toBeVisible({ timeout: 5_000 });

    await dialog.locator('#proj-name').fill(PROJECT_NAME);
    await dialog.locator('#proj-desc').fill(CREATED_DESC);
    await dialog.getByRole('button', { name: 'Create', exact: true }).click();

    await expect(dialog).toHaveCount(0, { timeout: 10_000 });
    await expect(projectCard(page)).toBeVisible();
    await expect(projectCard(page)).toContainText(CREATED_DESC);

    const p = await onlyProject();
    expect(p.description).toBe(CREATED_DESC);
    expect(p.parked ?? false).toBe(false);
  });

  test('2. search narrows the list to the project and an unknown name to the no-match panel', async ({ page }) => {
    await gotoProjects(page);
    const search = page.getByTestId('projects-search');

    await search.fill(PROJECT_NAME);
    await expect(page.getByTestId('projects-count')).toHaveText(/^1 of \d+ projects$/);
    await expect(projectCard(page)).toBeVisible();

    await search.fill(`zz-no-such-project-${TS}`);
    await expect(page.getByTestId('projects-no-match')).toHaveText('No projects match the current filter.');
    await expect(projectCard(page)).toHaveCount(0);

    await search.fill('');
    await expect(projectCard(page)).toBeVisible();
  });

  test('3. Edit saves a new description', async ({ page }) => {
    await gotoProjects(page);

    await projectCard(page).getByRole('button', { name: 'Edit project' }).click();
    const dialog = page.locator('dialog[aria-label="Edit project"]');
    await expect(dialog).toBeVisible({ timeout: 5_000 });
    await expect(dialog.getByRole('heading', { name: `Edit Project — ${PROJECT_NAME}` })).toBeVisible();

    const desc = dialog.locator('#edit-proj-desc');
    await expect(desc).toHaveValue(CREATED_DESC);
    await desc.fill(EDITED_DESC);
    await dialog.getByRole('button', { name: 'Save', exact: true }).click();

    await expect(dialog).toHaveCount(0, { timeout: 10_000 });
    await expect(projectCard(page)).toContainText(EDITED_DESC);
    await expect(projectCard(page)).not.toContainText(CREATED_DESC);

    expect((await onlyProject()).description).toBe(EDITED_DESC);
  });

  test('4. Park closes the intake and Resume reopens it', async ({ page }) => {
    await gotoProjects(page);
    const card = projectCard(page);
    const parkedBadge = card.locator('.badge', { hasText: 'parked' });

    await card.getByRole('button', { name: 'Park project' }).click();
    await expect(parkedBadge).toBeVisible({ timeout: 10_000 });
    await expect(card.getByRole('button', { name: 'Resume project' })).toBeVisible();
    expect((await onlyProject()).parked).toBe(true);

    await card.getByRole('button', { name: 'Resume project' }).click();
    await expect(parkedBadge).toHaveCount(0, { timeout: 10_000 });
    await expect(card.getByRole('button', { name: 'Park project' })).toBeVisible();
    expect((await onlyProject()).parked ?? false).toBe(false);
  });

  test('5. Delete, after the confirm dialog, removes the project', async ({ page }) => {
    await gotoProjects(page);

    await projectCard(page).getByRole('button', { name: 'Delete project' }).click();
    const dialog = page.locator('dialog[aria-label="Confirm delete project"]');
    await expect(dialog).toBeVisible({ timeout: 5_000 });
    await expect(dialog).toContainText(PROJECT_NAME);

    await dialog.getByRole('button', { name: 'Delete', exact: true }).click();
    await expect(dialog).toHaveCount(0, { timeout: 10_000 });
    await expect(projectCard(page)).toHaveCount(0, { timeout: 10_000 });

    expect(await listNamed()).toHaveLength(0);
  });
});
