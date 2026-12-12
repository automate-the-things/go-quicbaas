/**
 * ParametersView.test.ts
 *
 * The Parameters page drives every verb of the SDK's parameters family
 * (go-quicbaas#2371): list (with the next page), searchByTags, get, set
 * (create and edit), delete, and on a selection getBatch (export), setBatch
 * (import) and deleteBatch. A transport that refuses the family shows why.
 */

import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor } from '@testing-library/svelte';
import { TransportNotSupportedError } from '@quicbaas/sdk';

const host = {
  path: '/app/db/host',
  type: 'string',
  tags: { env: 'prod' },
  is_encrypted: false,
  audit_enabled: false,
  created_at: '2026-12-01T10:00:00Z',
  updated_at: '2026-12-02T10:00:00Z',
};
const port = { ...host, path: '/app/db/port', type: 'number', tags: {} };

vi.mock('../src/stores/sdkClient.ts', () => ({ getSDKClient: vi.fn() }));
vi.mock('../src/stores/toast.svelte.ts', () => ({ showToast: vi.fn() }));
vi.mock('../src/lib/download.ts', () => ({ downloadText: vi.fn() }));

import ParametersView from '../src/views/data/ParametersView.svelte';
import { getSDKClient } from '../src/stores/sdkClient.ts';
import { downloadText } from '../src/lib/download.ts';

function makeParams() {
  return {
    list: vi.fn().mockResolvedValue({ parameters: [host, port], has_more: false, timestamp: '' }),
    searchByTags: vi.fn().mockResolvedValue({ parameters: [host], has_more: false, timestamp: '' }),
    get: vi.fn().mockResolvedValue({ parameter: { ...host, value: 'ZGIuaW50ZXJuYWw=' }, timestamp: '' }),
    set: vi.fn().mockResolvedValue({ path: '/app/db/user', created: true, timestamp: '' }),
    delete: vi.fn().mockResolvedValue({ path: host.path, deleted: true, timestamp: '' }),
    getBatch: vi.fn().mockResolvedValue({ parameters: [{ ...host, value: 'ZGIuaW50ZXJuYWw=' }], timestamp: '' }),
    setBatch: vi.fn().mockResolvedValue({ results: [{ path: host.path, created: true, success: true }], timestamp: '' }),
    deleteBatch: vi.fn().mockResolvedValue({
      results: [{ path: host.path, deleted: true }, { path: port.path, deleted: true }],
      deleted_count: 2,
      timestamp: '',
    }),
  };
}

let params: ReturnType<typeof makeParams>;

async function renderLoaded() {
  render(ParametersView);
  await screen.findByText(host.path);
}

describe('ParametersView', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    params = makeParams();
    vi.mocked(getSDKClient).mockResolvedValue({ parameters: params } as never);
  });

  it('lists the parameters under / recursively without values', async () => {
    await renderLoaded();
    expect(params.list).toHaveBeenCalledWith({ prefix: '/', recursive: true, cursor: undefined });
    expect(screen.getByText(port.path)).toBeTruthy();
    expect(screen.getByText('env=prod')).toBeTruthy();
  });

  it('loads the next page with the cursor the server returned', async () => {
    params.list
      .mockResolvedValueOnce({ parameters: [host], has_more: true, next_cursor: 'c1', timestamp: '' })
      .mockResolvedValueOnce({ parameters: [port], has_more: false, timestamp: '' });
    await renderLoaded();
    await fireEvent.click(screen.getByRole('button', { name: 'Load more' }));
    await screen.findByText(port.path);
    expect(params.list).toHaveBeenLastCalledWith({ prefix: '/', recursive: true, cursor: 'c1' });
    expect(screen.getByText(host.path)).toBeTruthy();
  });

  it('searches by tag and clears back to the listing', async () => {
    await renderLoaded();
    await fireEvent.input(screen.getByLabelText('Tag search'), { target: { value: 'env=prod' } });
    await fireEvent.click(screen.getByRole('button', { name: /Search/ }));
    await waitFor(() =>
      expect(params.searchByTags).toHaveBeenCalledWith({ tags: { env: 'prod' }, prefix: '/', cursor: undefined }),
    );
    await waitFor(() => expect(screen.queryByText(port.path)).toBeNull());
    await fireEvent.click(screen.getByRole('button', { name: 'Clear search' }));
    await screen.findByText(port.path);
  });

  it('shows the decoded value of one parameter', async () => {
    await renderLoaded();
    await fireEvent.click(screen.getByRole('button', { name: `View ${host.path}` }));
    const value = await screen.findByLabelText('Parameter value');
    expect(params.get).toHaveBeenCalledWith(host.path);
    expect(value.textContent).toBe('db.internal');
  });

  it('creates a parameter without overwriting one at the path', async () => {
    await renderLoaded();
    await fireEvent.click(screen.getAllByRole('button', { name: /New Parameter/ })[0]);
    await fireEvent.input(screen.getByLabelText('Path'), { target: { value: '/app/db/user' } });
    await fireEvent.input(screen.getByLabelText('Value'), { target: { value: 'svc' } });
    await fireEvent.input(screen.getByLabelText('Tags (key=value, comma-separated)'), {
      target: { value: 'env=prod' },
    });
    await fireEvent.click(screen.getByRole('button', { name: 'Save', hidden: true }));
    await waitFor(() =>
      expect(params.set).toHaveBeenCalledWith('/app/db/user', {
        value: 'c3Zj',
        type: 'string',
        description: undefined,
        tags: { env: 'prod' },
        kms_key_id: undefined,
        overwrite: false,
      }),
    );
  });

  it('refuses a number value that is not a number without calling the server', async () => {
    await renderLoaded();
    await fireEvent.click(screen.getAllByRole('button', { name: /New Parameter/ })[0]);
    await fireEvent.input(screen.getByLabelText('Path'), { target: { value: '/app/db/port' } });
    await fireEvent.change(screen.getByLabelText('Type'), { target: { value: 'number' } });
    await fireEvent.input(screen.getByLabelText('Value'), { target: { value: 'abc' } });
    await fireEvent.click(screen.getByRole('button', { name: 'Save', hidden: true }));
    await screen.findByText('A number value must be a number.');
    expect(params.set).not.toHaveBeenCalled();
  });

  it('edits a parameter from its decrypted value and overwrites it', async () => {
    await renderLoaded();
    await fireEvent.click(screen.getByRole('button', { name: `Edit ${host.path}` }));
    const value = (await screen.findByLabelText('Value')) as HTMLTextAreaElement;
    expect(value.value).toBe('db.internal');
    await fireEvent.input(value, { target: { value: 'db2' } });
    await fireEvent.click(screen.getByRole('button', { name: 'Save', hidden: true }));
    await waitFor(() =>
      expect(params.set).toHaveBeenCalledWith(host.path, expect.objectContaining({ value: 'ZGIy', overwrite: true })),
    );
  });

  it('deletes one parameter after confirmation', async () => {
    await renderLoaded();
    await fireEvent.click(screen.getByRole('button', { name: `Delete ${host.path}` }));
    const dialog = screen.getByLabelText('Delete parameter confirmation');
    await fireEvent.click(dialog.querySelector('button.btn-error') as HTMLElement);
    await waitFor(() => expect(params.delete).toHaveBeenCalledWith(host.path));
  });

  it('deletes the selection in one batch', async () => {
    await renderLoaded();
    await fireEvent.click(screen.getByLabelText(`Select ${host.path}`));
    await fireEvent.click(screen.getByLabelText(`Select ${port.path}`));
    await fireEvent.click(screen.getByRole('button', { name: /Delete selected/ }));
    const dialog = screen.getByLabelText('Delete parameter confirmation');
    await fireEvent.click(dialog.querySelector('button.btn-error') as HTMLElement);
    await waitFor(() => expect(params.deleteBatch).toHaveBeenCalledWith([host.path, port.path]));
  });

  it('exports the selection decrypted as an import file', async () => {
    await renderLoaded();
    await fireEvent.click(screen.getByLabelText(`Select ${host.path}`));
    await fireEvent.click(screen.getByRole('button', { name: /Export/ }));
    await waitFor(() => expect(downloadText).toHaveBeenCalled());
    expect(params.getBatch).toHaveBeenCalledWith({ paths: [host.path], with_decryption: true });
    const [name, body] = vi.mocked(downloadText).mock.calls[0];
    expect(name).toBe('parameters.json');
    expect(JSON.parse(body).parameters[0]).toMatchObject({ path: host.path, value: 'ZGIuaW50ZXJuYWw=', type: 'string' });
  });

  it('imports an export file in one batch', async () => {
    await renderLoaded();
    await fireEvent.click(screen.getByRole('button', { name: /Import/ }));
    const file = { parameters: [{ path: host.path, value: 'ZGIuaW50ZXJuYWw=', type: 'string' }] };
    await fireEvent.input(screen.getByLabelText('Export file contents'), { target: { value: JSON.stringify(file) } });
    const dialog = screen.getByLabelText('Import parameters dialog');
    await fireEvent.click(dialog.querySelector('button.btn-primary') as HTMLElement);
    await waitFor(() => expect(params.setBatch).toHaveBeenCalledWith(file));
  });

  it('refuses an import that is not an export file', async () => {
    await renderLoaded();
    await fireEvent.click(screen.getByRole('button', { name: /Import/ }));
    await fireEvent.input(screen.getByLabelText('Export file contents'), { target: { value: '{"x":1}' } });
    const dialog = screen.getByLabelText('Import parameters dialog');
    await fireEvent.click(dialog.querySelector('button.btn-primary') as HTMLElement);
    await screen.findByText(/Not an export file/);
    expect(params.setBatch).not.toHaveBeenCalled();
  });

  it('says why when the transport does not carry the parameter store', async () => {
    params.list.mockRejectedValue(new TransportNotSupportedError('wails', 'parameters', 'not on the desktop', 'list'));
    render(ParametersView);
    const notice = await screen.findByRole('status', { name: 'Parameters unavailable' });
    expect(notice.textContent).toContain('wails');
    expect(screen.queryByRole('button', { name: /New Parameter/ })).toBeNull();
  });
});
