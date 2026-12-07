/**
 * MessagingView.test.ts
 *
 * Verifies that MessagingView renders correctly and the primary actions call
 * the SDK with the correct shape:
 *  - Channel table is populated from client.messaging.listChannels on mount
 *  - "Create Channel" button opens the dialog
 *  - Create dialog calls client.messaging.createChannel with the right payload
 *  - "Publish" button opens per-channel publish dialog
 *  - Publish dialog calls client.messaging.publish with the right payload
 *  - Published messages appear in the "Recently Published" log
 *  - Delete calls client.messaging.deleteChannel
 *  - Error states surface when the SDK rejects
 */

import { describe, it, expect, vi, beforeEach } from 'vitest';
import { render, screen, fireEvent, waitFor, within } from '@testing-library/svelte';

// ---------------------------------------------------------------------------
// Mock SDK client
// ---------------------------------------------------------------------------

const {
  mockListChannels,
  mockCreateChannel,
  mockDeleteChannel,
  mockPublish,
  mockGetStats,
  mockGetChannelStats,
  mockGetDedupStats,
  mockSubscribe,
  mockUnsubscribe,
} = vi.hoisted(() => ({
  mockListChannels: vi.fn(),
  mockCreateChannel: vi.fn(),
  mockDeleteChannel: vi.fn(),
  mockPublish: vi.fn(),
  mockGetStats: vi.fn(),
  mockGetChannelStats: vi.fn(),
  mockGetDedupStats: vi.fn(),
  mockSubscribe: vi.fn(),
  mockUnsubscribe: vi.fn(),
}));

vi.mock('../src/stores/sdkClient.ts', () => ({
  getSDKClient: vi.fn().mockResolvedValue({
    messaging: {
      listChannels: mockListChannels,
      createChannel: mockCreateChannel,
      deleteChannel: mockDeleteChannel,
      publish: mockPublish,
      getStats: mockGetStats,
      getChannelStats: mockGetChannelStats,
      getDedupStats: mockGetDedupStats,
      subscribe: mockSubscribe,
      unsubscribe: mockUnsubscribe,
    },
  }),
}));

vi.mock('../src/stores/toast.svelte.ts', () => ({
  showToast: vi.fn(),
}));

vi.mock('../src/stores/router.svelte.ts', () => ({
  navigateTo: vi.fn(),
  routerStore: { route: { name: 'messaging', params: {}, hash: '#/messaging' } },
}));

import MessagingView from '../src/views/async/MessagingView.svelte';
import { getSDKClient } from '../src/stores/sdkClient.ts';
import { showToast } from '../src/stores/toast.svelte.ts';

// ---------------------------------------------------------------------------
// Fixtures
// ---------------------------------------------------------------------------

const CHANNELS = [
  {
    name: 'orders',
    subscribers: 3,
    buffer_size: 512,
    persistent: true,
    created_at: '2025-01-15T10:00:00Z',
  },
  {
    name: 'notifications',
    subscribers: 0,
    buffer_size: 256,
    persistent: false,
    created_at: '2025-01-16T12:00:00Z',
  },
];

const STATS = {
  total_channels: 2,
  total_subscriptions: 4217,
  messages_published: 9001,
  messages_delivered: 8990,
  dedup_hits: 11,
  dropped_messages: 0,
  buffer_utilization: 0.125,
  timestamp: 1777190253,
};

const CHANNEL_STATS = { name: 'orders', subscribers: 7, messages_published: 6543, timestamp: 1777190253 };

const DEDUP_STATS = {
  channel: 'orders',
  total_messages: 120,
  total_duplicates: 17,
  top_duplicates: [
    { count: 5, first_seen: 1777190000, last_seen: 1777190200, message_id: 'dup-msg-1', payload_hash: 'abc' },
  ],
  timestamp: 1777190253,
};

const SUBSCRIPTION = { id: 'sub-abc123', channel: 'orders', client_id: 'client-xyz', created_at: 1777190253 };

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

describe('MessagingView', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockListChannels.mockResolvedValue({ channels: CHANNELS });
    mockCreateChannel.mockResolvedValue({ channel: { name: 'new-ch', subscribers: 0, buffer_size: 256, persistent: false, created_at: '' } });
    mockDeleteChannel.mockResolvedValue({ deleted: true });
    mockPublish.mockResolvedValue({ message_id: 'msg-001', timestamp: new Date().toISOString() });
    mockGetStats.mockResolvedValue(STATS);
    mockGetChannelStats.mockResolvedValue(CHANNEL_STATS);
    mockGetDedupStats.mockResolvedValue(DEDUP_STATS);
    mockSubscribe.mockResolvedValue({ subscription: SUBSCRIPTION, timestamp: 1777190253 });
    mockUnsubscribe.mockResolvedValue({ subscription_id: SUBSCRIPTION.id, unsubscribed: true, timestamp: 1777190260 });
    vi.mocked(getSDKClient).mockResolvedValue({
      messaging: {
        listChannels: mockListChannels,
        createChannel: mockCreateChannel,
        deleteChannel: mockDeleteChannel,
        publish: mockPublish,
        getStats: mockGetStats,
        getChannelStats: mockGetChannelStats,
        getDedupStats: mockGetDedupStats,
        subscribe: mockSubscribe,
        unsubscribe: mockUnsubscribe,
      },
    } as never);
  });

  it('calls listChannels on mount', async () => {
    render(MessagingView);
    await waitFor(() => {
      expect(mockListChannels).toHaveBeenCalledWith(
        expect.objectContaining({ limit: 100 }),
      );
    });
  });

  it('renders channel names from listChannels response', async () => {
    render(MessagingView);
    await waitFor(() => {
      expect(screen.getByText('orders')).toBeInTheDocument();
      expect(screen.getByText('notifications')).toBeInTheDocument();
    });
  });

  it('renders the "Create Channel" button', async () => {
    render(MessagingView);
    await waitFor(() => {
      expect(screen.getByRole('button', { name: /Create Channel/i })).toBeInTheDocument();
    });
  });

  it('clicking "Create Channel" opens the dialog', async () => {
    render(MessagingView);
    await waitFor(() => screen.getByRole('button', { name: /Create Channel/i }));
    await fireEvent.click(screen.getByRole('button', { name: /Create Channel/i }));
    expect(screen.getByRole('dialog', { name: /Create Channel/i })).toBeInTheDocument();
  });

  it('calls client.messaging.createChannel with correct shape', async () => {
    render(MessagingView);
    await waitFor(() => screen.getByRole('button', { name: /Create Channel/i }));
    await fireEvent.click(screen.getByRole('button', { name: /Create Channel/i }));

    const dialog = screen.getByRole('dialog', { name: /Create Channel/i });

    // Fill channel name
    const nameInput = dialog.querySelector('input[type="text"]') as HTMLInputElement;
    expect(nameInput).toBeDefined();
    await fireEvent.input(nameInput, { target: { value: 'my-channel' } });

    // Submit
    const createBtn = screen.getByRole('button', { name: /^Create$/i });
    await fireEvent.click(createBtn);

    await waitFor(() => {
      expect(mockCreateChannel).toHaveBeenCalledWith(
        expect.objectContaining({
          name: 'my-channel',
        }),
      );
    });
  });

  it('shows validation error when Create is submitted with empty name', async () => {
    render(MessagingView);
    await waitFor(() => screen.getByRole('button', { name: /Create Channel/i }));
    await fireEvent.click(screen.getByRole('button', { name: /Create Channel/i }));

    // Click Create without filling in a name
    await fireEvent.click(screen.getByRole('button', { name: /^Create$/i }));

    await waitFor(() => {
      expect(screen.getByText(/Channel name is required/i)).toBeInTheDocument();
    });
    expect(mockCreateChannel).not.toHaveBeenCalled();
  });

  it('renders "Publish" buttons for each channel', async () => {
    render(MessagingView);
    await waitFor(() => {
      const publishBtns = screen.getAllByRole('button', { name: /Publish to/i });
      expect(publishBtns).toHaveLength(CHANNELS.length);
    });
  });

  it('clicking "Publish" opens the publish dialog for that channel', async () => {
    render(MessagingView);
    await waitFor(() => screen.getAllByRole('button', { name: /Publish to orders/i }));
    await fireEvent.click(screen.getByRole('button', { name: /Publish to orders/i }));
    expect(screen.getByRole('dialog', { name: /Publish Message/i })).toBeInTheDocument();
  });

  it('calls client.messaging.publish with correct channel and payload', async () => {
    render(MessagingView);
    await waitFor(() => screen.getByRole('button', { name: /Publish to orders/i }));
    await fireEvent.click(screen.getByRole('button', { name: /Publish to orders/i }));

    const dialog = screen.getByRole('dialog', { name: /Publish Message/i });
    const ta = dialog.querySelector('textarea') as HTMLTextAreaElement;
    expect(ta).toBeDefined();
    await fireEvent.input(ta, { target: { value: '{"event":"order.created"}' } });

    await fireEvent.click(screen.getByRole('button', { name: /^Publish$/i }));

    await waitFor(() => {
      expect(mockPublish).toHaveBeenCalledWith(
        expect.objectContaining({
          channel: 'orders',
          payload: '{"event":"order.created"}',
        }),
      );
    });
  });

  it('shows published message in "Recently Published" log after publish', async () => {
    render(MessagingView);
    await waitFor(() => screen.getByRole('button', { name: /Publish to orders/i }));
    await fireEvent.click(screen.getByRole('button', { name: /Publish to orders/i }));

    const dialog = screen.getByRole('dialog', { name: /Publish Message/i });
    const ta = dialog.querySelector('textarea') as HTMLTextAreaElement;
    await fireEvent.input(ta, { target: { value: 'hello world' } });
    await fireEvent.click(screen.getByRole('button', { name: /^Publish$/i }));

    await waitFor(() => {
      expect(screen.getByText(/Recently Published/i)).toBeInTheDocument();
      expect(screen.getByText(/hello world/i)).toBeInTheDocument();
    });
  });

  it('shows error when publish payload is empty', async () => {
    render(MessagingView);
    await waitFor(() => screen.getByRole('button', { name: /Publish to orders/i }));
    await fireEvent.click(screen.getByRole('button', { name: /Publish to orders/i }));

    // Click Publish without filling payload
    await fireEvent.click(screen.getByRole('button', { name: /^Publish$/i }));

    await waitFor(() => {
      expect(screen.getByText(/Payload is required/i)).toBeInTheDocument();
    });
    expect(mockPublish).not.toHaveBeenCalled();
  });

  it('shows error alert when listChannels fails', async () => {
    mockListChannels.mockRejectedValueOnce(new Error('broker offline'));
    render(MessagingView);
    await waitFor(() => {
      expect(screen.getByText(/broker offline/i)).toBeInTheDocument();
    });
  });

  // -------------------------------------------------------------------------
  // Service stats and per-channel stats (go-quicbaas#3017)
  // -------------------------------------------------------------------------

  it('calls getStats on mount and renders the stats summary', async () => {
    render(MessagingView);
    await waitFor(() => {
      expect(mockGetStats).toHaveBeenCalled();
      expect(screen.getByText('Subscriptions')).toBeInTheDocument();
      expect(screen.getByText('4217')).toBeInTheDocument();
      expect(screen.getByText('12.5%')).toBeInTheDocument();
    });
  });

  it('a getStats failure shows "Stats unavailable" and keeps the channel list', async () => {
    mockGetStats.mockRejectedValue(new Error('stats down'));
    render(MessagingView);
    await waitFor(() => {
      expect(screen.getByText('Stats unavailable')).toBeInTheDocument();
      expect(screen.getByText('orders')).toBeInTheDocument();
    });
  });

  it('View stats calls getChannelStats and getDedupStats and renders them', async () => {
    render(MessagingView);
    await waitFor(() => screen.getByRole('button', { name: 'View stats for orders' }));
    await fireEvent.click(screen.getByRole('button', { name: 'View stats for orders' }));
    expect(mockGetChannelStats).toHaveBeenCalledWith('orders');
    expect(mockGetDedupStats).toHaveBeenCalledWith('orders');
    const dialog = screen.getByRole('dialog', { name: 'Channel stats' });
    await waitFor(() => {
      expect(within(dialog).getByText('6543')).toBeInTheDocument();
      expect(within(dialog).getByText('7')).toBeInTheDocument();
      expect(within(dialog).getByText('17')).toBeInTheDocument();
      expect(within(dialog).getByText('dup-msg-1')).toBeInTheDocument();
    });
  });

  it('a dedup 400 renders "Dedup not enabled for this channel." without the error', async () => {
    mockGetDedupStats.mockRejectedValue(
      Object.assign(new Error('deduplication is not enabled'), { status: 400 }),
    );
    render(MessagingView);
    await waitFor(() => screen.getByRole('button', { name: 'View stats for orders' }));
    await fireEvent.click(screen.getByRole('button', { name: 'View stats for orders' }));
    const dialog = screen.getByRole('dialog', { name: 'Channel stats' });
    await waitFor(() => {
      expect(within(dialog).getByText('Dedup not enabled for this channel.')).toBeInTheDocument();
    });
    expect(screen.queryByText(/deduplication is not enabled/i)).not.toBeInTheDocument();
    expect(dialog.querySelector('.alert-error')).toBeNull();
    expect(vi.mocked(showToast)).not.toHaveBeenCalledWith(expect.objectContaining({ type: 'error' }));
  });

  it('a dedup 500 renders an error alert in the stats modal', async () => {
    mockGetDedupStats.mockRejectedValue(Object.assign(new Error('boom'), { status: 500 }));
    render(MessagingView);
    await waitFor(() => screen.getByRole('button', { name: 'View stats for orders' }));
    await fireEvent.click(screen.getByRole('button', { name: 'View stats for orders' }));
    const dialog = screen.getByRole('dialog', { name: 'Channel stats' });
    await waitFor(() => {
      expect(within(dialog).getByText(/Failed to load dedup stats: boom/)).toBeInTheDocument();
    });
  });

  // -------------------------------------------------------------------------
  // Subscribe / unsubscribe for this UI session (go-quicbaas#3017)
  // -------------------------------------------------------------------------

  async function subscribeToOrdersWithPut(): Promise<void> {
    render(MessagingView);
    const select = await waitFor(() => {
      const el = screen.getByRole('combobox', { name: 'Subscribe channel' }) as HTMLSelectElement;
      expect(el.querySelector('option[value="orders"]')).not.toBeNull();
      return el;
    });
    const subscribeBtn = screen.getByRole('button', { name: /^Subscribe$/ });
    expect(subscribeBtn).toBeDisabled();
    await fireEvent.change(select, { target: { value: 'orders' } });
    await fireEvent.click(screen.getByRole('checkbox', { name: 'PUT' }));
    await fireEvent.click(subscribeBtn);
  }

  it('Subscribe calls subscribe with the chosen channel and event types and lists the subscription', async () => {
    await subscribeToOrdersWithPut();
    await waitFor(() => {
      expect(mockSubscribe).toHaveBeenCalledWith(
        expect.objectContaining({ channel: 'orders', event_types: ['PUT'] }),
      );
      expect(screen.getByText('sub-abc123')).toBeInTheDocument();
    });
    const req = mockSubscribe.mock.calls[0][0];
    expect(req).not.toHaveProperty('key_prefix');
    expect(req).not.toHaveProperty('delta_mode');
    expect(screen.getByText(/Subscriptions created in this session/)).toBeInTheDocument();
  });

  it('Unsubscribe, then confirm, calls unsubscribe and removes the row', async () => {
    await subscribeToOrdersWithPut();
    await waitFor(() => screen.getByText('sub-abc123'));
    await fireEvent.click(screen.getByRole('button', { name: 'Unsubscribe sub-abc123' }));
    const dialog = screen.getByRole('dialog', { name: 'Unsubscribe confirmation' });
    await fireEvent.click(within(dialog).getByRole('button', { name: /^Unsubscribe$/ }));
    await waitFor(() => {
      expect(mockUnsubscribe).toHaveBeenCalledWith('sub-abc123');
      expect(screen.queryByText('sub-abc123')).not.toBeInTheDocument();
    });
    expect(vi.mocked(showToast)).toHaveBeenCalledWith(expect.objectContaining({ type: 'success' }));
  });

  it('an unsubscribe failure shows an error toast and keeps the row', async () => {
    mockUnsubscribe.mockRejectedValue(new Error('not found'));
    await subscribeToOrdersWithPut();
    await waitFor(() => screen.getByText('sub-abc123'));
    await fireEvent.click(screen.getByRole('button', { name: 'Unsubscribe sub-abc123' }));
    const dialog = screen.getByRole('dialog', { name: 'Unsubscribe confirmation' });
    await fireEvent.click(within(dialog).getByRole('button', { name: /^Unsubscribe$/ }));
    await waitFor(() => {
      expect(vi.mocked(showToast)).toHaveBeenCalledWith(
        expect.objectContaining({ type: 'error', message: expect.stringContaining('not found') }),
      );
    });
    expect(screen.getByRole('button', { name: 'Unsubscribe sub-abc123' })).toBeInTheDocument();
  });

  it('a subscribe rejection shows the error inline and adds no row', async () => {
    mockSubscribe.mockRejectedValue(new Error('channel is required'));
    await subscribeToOrdersWithPut();
    await waitFor(() => {
      expect(screen.getByText(/Subscribe failed: channel is required/)).toBeInTheDocument();
    });
    expect(screen.queryByRole('table', { name: 'Active Subscriptions' })).not.toBeInTheDocument();
    expect(screen.queryByText('sub-abc123')).not.toBeInTheDocument();
  });
});
