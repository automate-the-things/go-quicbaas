/**
 * BackupView.test.ts
 *
 * Verifies that BackupView lists every backup through client.backups.list
 * (asking again with total_count), shows ID and type, marks backups with no
 * shards, shows the empty state, creates a backup and lists again, verifies one inline and
 * deletes one only after confirmation, restores one only after its confirm
 * dialog, and that its error alert retries.
 * Also checks that #/backup is routed to the view.
 */

import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, waitFor, fireEvent, within } from '@testing-library/svelte';

vi.mock('../src/stores/sdkClient.ts', () => ({
  getSDKClient: vi.fn(),
}));

vi.mock('../src/stores/toast.svelte.ts', () => ({
  showToast: vi.fn(),
}));

import BackupView from '../src/views/cluster/BackupView.svelte';
import { getSDKClient } from '../src/stores/sdkClient.ts';
import { showToast } from '../src/stores/toast.svelte.ts';
import { navigate } from '../src/stores/navigation.svelte.ts';
import { routerStore } from '../src/stores/router.svelte.ts';
import { resetBackupOps, backupOps } from '../src/stores/backupOps.svelte.ts';
import { flushSync } from 'svelte';
import { TransportNotSupportedError, GrpcWebNotImplementedError } from '@quicbaas/sdk';

const mockList = vi.fn();
const mockCreate = vi.fn();
const mockDelete = vi.fn();
const mockVerify = vi.fn();
const mockRestore = vi.fn();

const BACKUPS = [
  { backup_id: 'backup-1', name: 'full', description: 'Backup created at 2023-11-14T22:13:20Z', timestamp: 1700000000000000000, size: 2048, status: 'completed', shards: [1, 2] },
  { backup_id: 'backup-2', name: 'incremental', description: 'Backup created at 2023-11-16T02:00:00Z', timestamp: 1700100000000000000, size: 10, status: 'completed', shards: [] },
];

function rows(n: number) {
  return Array.from({ length: n }, (_, i) => ({
    backup_id: `backup-${i}`, name: 'full', timestamp: 1700000000000000000, size: 1, status: 'completed', shards: [1],
  }));
}

beforeEach(() => {
  vi.clearAllMocks();
  resetBackupOps();
  mockList.mockResolvedValue({ backups: BACKUPS, total_count: 2 });
  mockCreate.mockResolvedValue({ backup_id: 'backup-3', timestamp: 1, size: 0, status: 'pending' });
  mockDelete.mockResolvedValue({ success: true });
  mockVerify.mockResolvedValue({ valid: true, checksum_match: true });
  mockRestore.mockResolvedValue({ job_id: 'restore-backup-1', status: 'completed', progress: 100 });
  vi.mocked(getSDKClient).mockResolvedValue({
    backups: { list: mockList, create: mockCreate, delete: mockDelete, verify: mockVerify, restore: mockRestore },
  } as never);
});

afterEach(() => {
  vi.restoreAllMocks();
});

describe('BackupView', () => {
  it('renders the page heading with icon', async () => {
    const { container } = render(BackupView);
    await waitFor(() => {
      const h1 = container.querySelector('h1');
      expect(h1).not.toBeNull();
      expect(h1!.textContent).toContain('Backup');
      expect(container.querySelector('header.page-header svg')).not.toBeNull();
    });
  });

  it('renders a row per backup', async () => {
    render(BackupView);
    await waitFor(() => {
      expect(screen.getByText('backup-1')).toBeInTheDocument();
      expect(screen.getByText('backup-2')).toBeInTheDocument();
    });
    expect(screen.getByText('full')).toBeInTheDocument();
    expect(screen.getByText('incremental')).toBeInTheDocument();
    expect(screen.queryByText(/Backup created at/)).toBeNull();
    expect(screen.getByText('2.0 KiB')).toBeInTheDocument();
    expect(screen.getByText('2 backups')).toBeInTheDocument();
    expect(mockList.mock.calls[0]).toEqual([{ limit: 100 }]);
  });

  it('marks a backup that captured no shards', async () => {
    render(BackupView);
    await waitFor(() => expect(screen.getByText('backup-2')).toBeInTheDocument());
    expect(screen.getAllByText('no shard data')).toHaveLength(1);
    expect(screen.getByRole('note')).toHaveTextContent('0 shards');
  });

  it('fetches every backup through total_count', async () => {
    mockList
      .mockResolvedValueOnce({ backups: rows(100), total_count: 150 })
      .mockResolvedValueOnce({ backups: rows(150), total_count: 150 });
    render(BackupView);
    await waitFor(() => expect(screen.getByText('150 backups')).toBeInTheDocument());
    expect(mockList.mock.calls).toEqual([[{ limit: 100 }], [{ limit: 150 }]]);
  });

  it('asks again when unreadable records shorten the first page', async () => {
    mockList
      .mockResolvedValueOnce({ backups: rows(99), total_count: 150 })
      .mockResolvedValueOnce({ backups: rows(149), total_count: 150 });
    render(BackupView);
    await waitFor(() =>
      expect(screen.getByText('149 of 150 backups; 1 could not be read')).toBeInTheDocument(),
    );
    expect(mockList.mock.calls).toEqual([[{ limit: 100 }], [{ limit: 150 }]]);
  });

  it('does not ask again when total_count fits the first page', async () => {
    mockList.mockResolvedValue({ backups: rows(99), total_count: 100 });
    render(BackupView);
    await waitFor(() =>
      expect(screen.getByText('99 of 100 backups; 1 could not be read')).toBeInTheDocument(),
    );
    expect(mockList).toHaveBeenCalledTimes(1);
  });

  it('says how many backups could not be read', async () => {
    mockList.mockResolvedValue({ backups: BACKUPS, total_count: 3 });
    render(BackupView);
    await waitFor(() =>
      expect(screen.getByText('2 of 3 backups; 1 could not be read')).toBeInTheDocument(),
    );
    expect(mockList).toHaveBeenCalledTimes(1);
  });

  it('shows the empty state', async () => {
    mockList.mockResolvedValue({ backups: [], total_count: 0 });
    render(BackupView);
    await waitFor(() => expect(screen.getByText('No backups yet')).toBeInTheDocument());
  });

  it('creates a backup and lists again', async () => {
    render(BackupView);
    await waitFor(() => expect(screen.getByText('backup-1')).toBeInTheDocument());
    const button = screen.getByRole('button', { name: /^create$/i });
    expect(button).toBeEnabled();
    await fireEvent.click(button);
    await waitFor(() => expect(mockCreate).toHaveBeenCalledTimes(1));
    expect(mockCreate).toHaveBeenCalledWith();
    await waitFor(() =>
      expect(showToast).toHaveBeenCalledWith('success', expect.stringContaining('backup-3')),
    );
    await waitFor(() => expect(mockList).toHaveBeenCalledTimes(2));
  });

  it('shows a create failure as an error toast and keeps the list', async () => {
    mockCreate.mockRejectedValueOnce(new Error('backup store unavailable'));
    render(BackupView);
    await waitFor(() => expect(screen.getByText('backup-1')).toBeInTheDocument());
    await fireEvent.click(screen.getByRole('button', { name: /^create$/i }));
    await waitFor(() => expect(showToast).toHaveBeenCalledWith('error', 'backup store unavailable'));
    expect(screen.getByText('backup-1')).toBeInTheDocument();
    expect(screen.getByText('backup-2')).toBeInTheDocument();
  });

  it('disables Create while it runs', async () => {
    let resolve!: (v: unknown) => void;
    mockCreate.mockReturnValueOnce(new Promise((r) => { resolve = r; }));
    render(BackupView);
    await waitFor(() => expect(screen.getByText('backup-1')).toBeInTheDocument());
    await fireEvent.click(screen.getByRole('button', { name: /^create$/i }));
    await waitFor(() => expect(screen.getByRole('button', { name: /^create$/i })).toBeDisabled());
    resolve({ backup_id: 'backup-3', timestamp: 1, size: 0, status: 'completed' });
    await waitFor(() => expect(screen.getByRole('button', { name: /^create$/i })).toBeEnabled());
    expect(mockCreate).toHaveBeenCalledTimes(1);
  });

  it('disables Create while the list shows an error', async () => {
    mockList.mockRejectedValueOnce(new Error('boom'));
    render(BackupView);
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('boom'));
    expect(screen.getByRole('button', { name: /^create$/i })).toBeDisabled();
  });

  it('shows Valid after verify', async () => {
    render(BackupView);
    await waitFor(() => expect(screen.getByText('backup-1')).toBeInTheDocument());
    await fireEvent.click(screen.getAllByRole('button', { name: 'Verify' })[0]);
    await waitFor(() => expect(mockVerify).toHaveBeenCalledWith('backup-1'));
    await waitFor(() => expect(screen.getByText('Valid')).toBeInTheDocument());
  });

  it('shows the issues when verify finds the backup invalid', async () => {
    mockVerify.mockResolvedValue({ valid: false, checksum_match: false, issues: ['checksum mismatch'] });
    render(BackupView);
    await waitFor(() => expect(screen.getByText('backup-1')).toBeInTheDocument());
    await fireEvent.click(screen.getAllByRole('button', { name: 'Verify' })[0]);
    await waitFor(() => expect(screen.getByText('checksum mismatch')).toBeInTheDocument());
  });

  it('deletes after confirmation', async () => {
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(true);
    render(BackupView);
    await waitFor(() => expect(screen.getByText('backup-1')).toBeInTheDocument());
    await fireEvent.click(screen.getAllByRole('button', { name: 'Delete' })[0]);
    expect(confirm).toHaveBeenCalledWith(expect.stringContaining('backup-1'));
    await waitFor(() => expect(mockDelete).toHaveBeenCalledWith('backup-1'));
    await waitFor(() => expect(mockList).toHaveBeenCalledTimes(2));
  });

  it('does not delete when confirmation is declined', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(false);
    render(BackupView);
    await waitFor(() => expect(screen.getByText('backup-1')).toBeInTheDocument());
    await fireEvent.click(screen.getAllByRole('button', { name: 'Delete' })[0]);
    expect(mockDelete).not.toHaveBeenCalled();
  });

  it('shows an error alert whose Retry lists again', async () => {
    mockList.mockRejectedValueOnce(new Error('boom'));
    render(BackupView);
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('boom'));
    await fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
    await waitFor(() => expect(mockList).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(screen.getByText('backup-1')).toBeInTheDocument());
  });

  it('shows that backups are not available when the transport refuses the family', async () => {
    mockList.mockRejectedValue(new TransportNotSupportedError('wails', 'backups', 'no Wails binding', 'list'));
    render(BackupView);
    await waitFor(() =>
      expect(screen.getByRole('alert')).toHaveTextContent('Backups are not available over this connection'),
    );
    expect(screen.queryByText(/does not carry/)).not.toBeInTheDocument();
  });

  it('shows that backups are not available over gRPC-Web', async () => {
    mockList.mockRejectedValue(new GrpcWebNotImplementedError('backups.list'));
    render(BackupView);
    await waitFor(() =>
      expect(screen.getByRole('alert')).toHaveTextContent('Backups are not available over this connection'),
    );
    expect(screen.queryByText(/not implemented/)).not.toBeInTheDocument();
  });

  it('shows a refused create as not available', async () => {
    mockCreate.mockRejectedValueOnce(new TransportNotSupportedError('wails', 'backups', 'no Wails binding', 'create'));
    render(BackupView);
    await waitFor(() => expect(screen.getByText('backup-1')).toBeInTheDocument());
    await fireEvent.click(screen.getByRole('button', { name: /^create$/i }));
    await waitFor(() =>
      expect(showToast).toHaveBeenCalledWith('error', 'Backups are not available over this connection'),
    );
  });

  const restoreDialog = () => screen.getByRole('dialog', { name: 'Restore backup confirmation' });
  const queryRestoreDialog = () => screen.queryByRole('dialog', { name: 'Restore backup confirmation' });

  async function openRestore(index = 0): Promise<HTMLElement> {
    render(BackupView);
    await waitFor(() => expect(screen.getByText('backup-1')).toBeInTheDocument());
    await fireEvent.click(screen.getAllByRole('button', { name: 'Restore' })[index]);
    return restoreDialog();
  }

  it('asks for confirmation before a restore', async () => {
    const dialog = await openRestore();
    expect(dialog).toHaveTextContent('backup-1');
    expect(dialog).toHaveTextContent('cannot be undone');
    expect(mockRestore).not.toHaveBeenCalled();
  });

  it('restores after confirmation and says so', async () => {
    const dialog = await openRestore();
    await fireEvent.click(within(dialog).getByRole('button', { name: 'Restore backup' }));
    await waitFor(() => expect(mockRestore).toHaveBeenCalledTimes(1));
    expect(mockRestore).toHaveBeenCalledWith('backup-1');
    await waitFor(() =>
      expect(showToast).toHaveBeenCalledWith('success', expect.stringContaining('backup-1')),
    );
    expect(queryRestoreDialog()).toBeNull();
  });

  it('does not restore when the dialog is cancelled', async () => {
    const dialog = await openRestore();
    await fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
    await waitFor(() => expect(queryRestoreDialog()).toBeNull());
    expect(mockRestore).not.toHaveBeenCalled();
  });

  it('shows a restore failure as an error toast', async () => {
    mockRestore.mockRejectedValueOnce(new Error('backup store unavailable'));
    const dialog = await openRestore();
    await fireEvent.click(within(dialog).getByRole('button', { name: 'Restore backup' }));
    await waitFor(() => expect(showToast).toHaveBeenCalledWith('error', 'backup store unavailable'));
    expect(screen.getByText('backup-1')).toBeInTheDocument();
    expect(screen.getByText('backup-2')).toBeInTheDocument();
  });

  it('disables every Restore and Create while a restore runs', async () => {
    let resolve!: (v: unknown) => void;
    mockRestore.mockReturnValueOnce(new Promise((r) => { resolve = r; }));
    const dialog = await openRestore();
    await fireEvent.click(within(dialog).getByRole('button', { name: 'Restore backup' }));
    await waitFor(() => expect(mockRestore).toHaveBeenCalledTimes(1));
    await waitFor(() => {
      for (const b of screen.getAllByRole('button', { name: 'Restore' })) expect(b).toBeDisabled();
      expect(screen.getByRole('button', { name: 'Create' })).toBeDisabled();
    });
    resolve({ job_id: 'restore-backup-1', status: 'completed', progress: 100 });
    await waitFor(() => {
      expect(screen.getByRole('button', { name: 'Create' })).toBeEnabled();
      expect(screen.getAllByRole('button', { name: 'Restore' })[0]).toBeEnabled();
    });
  });

  it('disables every Restore while a create runs', async () => {
    let resolve!: (v: unknown) => void;
    mockCreate.mockReturnValueOnce(new Promise((r) => { resolve = r; }));
    render(BackupView);
    await waitFor(() => expect(screen.getByText('backup-1')).toBeInTheDocument());
    await fireEvent.click(screen.getByRole('button', { name: /^create$/i }));
    await waitFor(() => expect(mockCreate).toHaveBeenCalledTimes(1));
    await waitFor(() => {
      for (const b of screen.getAllByRole('button', { name: 'Restore' })) expect(b).toBeDisabled();
    });
    resolve({ backup_id: 'backup-3', timestamp: 1, size: 0, status: 'completed' });
    await waitFor(() => expect(screen.getAllByRole('button', { name: 'Restore' })[0]).toBeEnabled());
  });

  it('keeps Create and Restore off after navigating away during a restore', async () => {
    let resolve!: (v: unknown) => void;
    mockRestore.mockReturnValueOnce(new Promise((r) => { resolve = r; }));
    const first = render(BackupView);
    await waitFor(() => expect(screen.getByText('backup-1')).toBeInTheDocument());
    await fireEvent.click(screen.getAllByRole('button', { name: 'Restore' })[0]);
    await fireEvent.click(within(restoreDialog()).getByRole('button', { name: 'Restore backup' }));
    await waitFor(() => expect(mockRestore).toHaveBeenCalledTimes(1));
    first.unmount();
    render(BackupView);
    await waitFor(() => expect(screen.getByText('backup-1')).toBeInTheDocument());
    for (const b of screen.getAllByRole('button', { name: 'Restore' })) expect(b).toBeDisabled();
    expect(screen.getByRole('button', { name: /^create$/i })).toBeDisabled();
    resolve({ job_id: 'restore-backup-1', status: 'completed', progress: 100 });
    await waitFor(() => {
      expect(screen.getByRole('button', { name: /^create$/i })).toBeEnabled();
      expect(screen.getAllByRole('button', { name: 'Restore' })[0]).toBeEnabled();
    });
  });

  it('keeps Restore off after navigating away during a create', async () => {
    let resolve!: (v: unknown) => void;
    mockCreate.mockReturnValueOnce(new Promise((r) => { resolve = r; }));
    const first = render(BackupView);
    await waitFor(() => expect(screen.getByText('backup-1')).toBeInTheDocument());
    await fireEvent.click(screen.getByRole('button', { name: /^create$/i }));
    await waitFor(() => expect(mockCreate).toHaveBeenCalledTimes(1));
    first.unmount();
    render(BackupView);
    await waitFor(() => expect(screen.getByText('backup-1')).toBeInTheDocument());
    for (const b of screen.getAllByRole('button', { name: 'Restore' })) expect(b).toBeDisabled();
    expect(screen.getByRole('button', { name: /^create$/i })).toBeDisabled();
    resolve({ backup_id: 'backup-3', timestamp: 1, size: 0, status: 'completed' });
    await waitFor(() => {
      expect(screen.getAllByRole('button', { name: 'Restore' })[0]).toBeEnabled();
      expect(screen.getByRole('button', { name: /^create$/i })).toBeEnabled();
    });
  });

  it("keeps a running delete's buttons off while another backup verifies", async () => {
    mockList.mockResolvedValue({ backups: rows(3), total_count: 3 });
    vi.spyOn(window, 'confirm').mockReturnValue(true);
    let resolveDelete!: (v: unknown) => void;
    let resolveVerify!: (v: unknown) => void;
    mockDelete.mockReturnValueOnce(new Promise((r) => { resolveDelete = r; }));
    mockVerify.mockReturnValueOnce(new Promise((r) => { resolveVerify = r; }));
    render(BackupView);
    await waitFor(() => expect(screen.getByText('backup-0')).toBeInTheDocument());
    await fireEvent.click(screen.getAllByRole('button', { name: 'Delete' })[0]);
    await waitFor(() => expect(mockDelete).toHaveBeenCalledWith('backup-0'));
    await fireEvent.click(screen.getAllByRole('button', { name: 'Verify' })[1]);
    await waitFor(() => expect(mockVerify).toHaveBeenCalledWith('backup-1'));
    await waitFor(() => {
      expect(screen.getAllByRole('button', { name: 'Delete' })[0]).toBeDisabled();
      expect(screen.getAllByRole('button', { name: 'Restore' })[0]).toBeDisabled();
      expect(screen.getAllByRole('button', { name: 'Verify' })[1]).toBeDisabled();
    });
    resolveVerify({ valid: true, checksum_match: true });
    await waitFor(() => expect(screen.getAllByRole('button', { name: 'Verify' })[1]).toBeEnabled());
    expect(screen.getAllByRole('button', { name: 'Delete' })[0]).toBeDisabled();
    expect(screen.getAllByRole('button', { name: 'Restore' })[0]).toBeDisabled();
    resolveDelete({ success: true });
    await waitFor(() => {
      expect(screen.getAllByRole('button', { name: 'Delete' })[0]).toBeEnabled();
      expect(screen.getAllByRole('button', { name: 'Restore' })[0]).toBeEnabled();
    });
  });

  it('a create that finishes after navigation lists the new backup in the mounted view', async () => {
    let resolve!: (v: unknown) => void;
    mockCreate.mockReturnValueOnce(new Promise((r) => { resolve = r; }));
    const first = render(BackupView);
    await waitFor(() => expect(screen.getByText('backup-1')).toBeInTheDocument());
    await fireEvent.click(screen.getByRole('button', { name: /^create$/i }));
    await waitFor(() => expect(mockCreate).toHaveBeenCalledTimes(1));
    first.unmount();
    render(BackupView);
    await waitFor(() => expect(screen.getByText('backup-1')).toBeInTheDocument());
    mockList.mockResolvedValue({
      backups: [...BACKUPS, { ...BACKUPS[0], backup_id: 'backup-3' }],
      total_count: 3,
    });
    resolve({ backup_id: 'backup-3', timestamp: 1, size: 0, status: 'completed' });
    await waitFor(() => {
      expect(screen.getByText('backup-3')).toBeInTheDocument();
      expect(screen.getByRole('button', { name: /^create$/i })).toBeEnabled();
    });
  });

  function deferredLists() {
    const settle: { resolve: (v: unknown) => void; reject: (e: unknown) => void }[] = [];
    const next = () => new Promise((resolve, reject) => { settle.push({ resolve, reject }); });
    mockList.mockImplementationOnce(next).mockImplementationOnce(next);
    return settle;
  }

  const WITH_THIRD = {
    backups: [...BACKUPS, { ...BACKUPS[0], backup_id: 'backup-3' }],
    total_count: 3,
  };

  it('an older list response does not overwrite a newer one', async () => {
    const lists = deferredLists();
    render(BackupView);
    await waitFor(() => expect(mockList).toHaveBeenCalledTimes(1));
    backupOps.listVersion += 1;
    flushSync();
    await waitFor(() => expect(mockList).toHaveBeenCalledTimes(2));
    lists[1].resolve(WITH_THIRD);
    await waitFor(() => expect(screen.getByText('backup-3')).toBeInTheDocument());
    lists[0].resolve({ backups: BACKUPS, total_count: 2 });
    await new Promise((r) => setTimeout(r, 0));
    flushSync();
    expect(screen.getByText('backup-3')).toBeInTheDocument();
    expect(screen.getByText(/3 backups/)).toBeInTheDocument();
  });

  it('an older list failure does not replace a newer result', async () => {
    const lists = deferredLists();
    render(BackupView);
    await waitFor(() => expect(mockList).toHaveBeenCalledTimes(1));
    backupOps.listVersion += 1;
    flushSync();
    await waitFor(() => expect(mockList).toHaveBeenCalledTimes(2));
    lists[1].resolve(WITH_THIRD);
    await waitFor(() => expect(screen.getByText('backup-3')).toBeInTheDocument());
    lists[0].reject(new Error('stale failure'));
    await new Promise((r) => setTimeout(r, 0));
    flushSync();
    expect(screen.queryByText(/stale failure/)).not.toBeInTheDocument();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(screen.getByText('backup-3')).toBeInTheDocument();
  });

  it('does not restore from an open dialog while a create runs', async () => {
    let resolve!: (v: unknown) => void;
    mockCreate.mockReturnValueOnce(new Promise((r) => { resolve = r; }));
    const dialog = await openRestore();
    await fireEvent.click(screen.getByRole('button', { name: /^create$/i }));
    await waitFor(() => expect(mockCreate).toHaveBeenCalledTimes(1));
    const confirm = within(dialog).getByRole('button', { name: 'Restore backup' });
    expect(confirm).toBeDisabled();
    await fireEvent.click(confirm);
    expect(mockRestore).not.toHaveBeenCalled();
    resolve({ backup_id: 'backup-3', timestamp: 1, size: 0, status: 'completed' });
    await waitFor(() =>
      expect(within(restoreDialog()).getByRole('button', { name: 'Restore backup' })).toBeEnabled(),
    );
    await fireEvent.click(within(restoreDialog()).getByRole('button', { name: 'Restore backup' }));
    await waitFor(() => expect(mockRestore).toHaveBeenCalledTimes(1));
    expect(mockRestore).toHaveBeenCalledWith('backup-1');
  });

  it('disables Restore for a backup with no shard data', async () => {
    render(BackupView);
    await waitFor(() => expect(screen.getByText('backup-2')).toBeInTheDocument());
    const [first, second] = screen.getAllByRole('button', { name: 'Restore' });
    expect(second).toBeDisabled();
    expect(second.getAttribute('title')).toContain('no shard data');
    expect(first).toBeEnabled();
  });
});

describe('backup routing', () => {
  it('navigate("backup") sets the hash to #/backup', () => {
    window.location.hash = '#/dashboard';
    navigate('backup');
    expect(window.location.hash).toBe('#/backup');
  });

  it('the router maps #/backup to the backup route', async () => {
    window.location.hash = '#/backup';
    await waitFor(() => expect(routerStore.name).toBe('backup'));
  });
});
