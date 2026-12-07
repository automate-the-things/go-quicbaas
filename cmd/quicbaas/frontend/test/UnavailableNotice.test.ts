/**
 * UnavailableNotice.test.ts
 *
 * Verifies that UnavailableNotice renders nothing for an available feature,
 * the enable-it banner for a server reason, and the transport refusal for a
 * transport reason.
 */

import { describe, it, expect, beforeEach } from 'vitest';
import { render, screen } from '@testing-library/svelte';
import UnavailableNotice from '../src/components/core/UnavailableNotice.svelte';
import { capabilities } from '../src/stores/capabilities.svelte.ts';

describe('UnavailableNotice', () => {
  beforeEach(() => {
    capabilities.reset();
  });

  it('renders nothing when the feature is available', () => {
    render(UnavailableNotice, { props: { feature: 'timeseries', id: 'ts-unavail' } });
    expect(screen.queryByRole('alert')).toBeNull();
  });

  it('renders the enable banner for a server reason', () => {
    capabilities.markUnavailable('timeseries', { kind: 'server' });
    render(UnavailableNotice, { props: { feature: 'timeseries', id: 'ts-unavail' } });
    const alerts = screen.getAllByRole('alert');
    expect(alerts).toHaveLength(1);
    const alert = alerts[0];
    expect(alert).toHaveClass('alert-info');
    expect(alert).toHaveAttribute('id', 'ts-unavail');
    expect(alert).toHaveTextContent('QUICBAAS_TIMESERIES_ENABLED');
    expect(alert).toHaveTextContent('timeseries.enabled');
  });

  it('renders the transport refusal for a transport reason', () => {
    capabilities.markUnavailable('timeseries', { kind: 'transport', transport: 'grpc-web', detail: 'no gRPC-Web service' });
    render(UnavailableNotice, { props: { feature: 'timeseries', id: 'ts-unavail' } });
    const alert = screen.getByRole('alert');
    expect(alert).toHaveClass('alert-info');
    expect(alert).toHaveAttribute('id', 'ts-unavail');
    expect(alert).toHaveTextContent('Time series storage');
    expect(alert).toHaveTextContent('grpc-web');
    expect(alert).toHaveTextContent('no gRPC-Web service');
    expect(alert).not.toHaveTextContent('QUICBAAS_TIMESERIES_ENABLED');
  });
});
