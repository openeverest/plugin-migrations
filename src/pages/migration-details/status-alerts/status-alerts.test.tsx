import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { Migration } from '../../../api/migrations.types';
import { StatusAlerts } from './status-alerts';

const migration: Migration = {
  id: 'mig-1',
  name: 'orders',
  engine: 'pcsm',
  source: { type: 'external', display: 'source:27017' },
  target: { type: 'instance', k8sCluster: 'main', namespace: 'shop', name: 'orders' },
  options: {},
  createdAt: '2026-12-10T12:00:00Z',
  phase: 'completed',
  message: '',
  error: '',
  warnings: [],
  progress: { bytesTotal: 100, bytesCopied: 100, lagSeconds: 0, eventsApplied: 8, readyForCutover: false },
  allowedActions: ['delete'],
};

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe('StatusAlerts migration warnings', () => {
  it('reports omitted warnings even when no individual warning fits', () => {
    render(<StatusAlerts migration={{ ...migration, omittedWarnings: 12 }} />);
    expect(screen.getByRole('alert').textContent).toContain('Details for 12 warnings were omitted');
    expect(screen.queryByRole('button')).toBeNull();
  });

  it('copies the full warning without opening the details', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal('navigator', { clipboard: { writeText } });
    render(<StatusAlerts migration={{ ...migration, warnings: [{
      code: 'unsuccessfulIndex',
      message: 'Duplicate values found.',
      details: { namespace: 'shop.orders', indexName: 'order_idx', type: 'failed', keys: { x: 1 } },
    }] }} />);

    const title = 'Could not finalize index order_idx on shop.orders';
    fireEvent.click(screen.getByRole('button', { name: 'Copy warning' }));
    expect(writeText).toHaveBeenCalledWith(`${title}\nDuplicate values found.\nIndex keys: {"x":1}`);
    expect(await screen.findByText('Copied to clipboard')).toBeTruthy();
    expect(screen.getByRole('button', { name: title }).getAttribute('aria-expanded')).toBe('false');
  });

  it('reports a clipboard failure and keeps the details open for manual copying', async () => {
    vi.stubGlobal('navigator', { clipboard: { writeText: vi.fn().mockRejectedValue(new Error('Denied')) } });
    render(<StatusAlerts migration={{ ...migration, warnings: [{
      code: 'unsuccessfulIndex',
      message: 'Duplicate values found.',
      details: { namespace: 'shop.orders', indexName: 'order_idx' },
    }] }} />);

    const toggle = screen.getByRole('button', { name: /Could not finalize index/ });
    fireEvent.click(toggle);
    fireEvent.click(screen.getByRole('button', { name: 'Copy warning' }));
    expect(await screen.findByText(/Could not copy/)).toBeTruthy();
    expect(toggle.getAttribute('aria-expanded')).toBe('true');
  });

  it('summarizes an index warning and toggles its reason and keys', async () => {
    const reason = 'convert to unique: x_unique_idx: Cannot convert the index to unique.';
    render(<StatusAlerts migration={{ ...migration, warnings: [{
      code: 'unsuccessfulIndex',
      message: reason,
      details: { namespace: 'shop.orders', indexName: 'x_unique_idx', type: 'failed', keys: { x: 1 } },
    }] }} />);

    const toggle = screen.getByRole('button', { name: 'Could not make index x_unique_idx unique on shop.orders' });
    const details = screen.getByText(reason).closest('[id]')!;
    expect(toggle.getAttribute('aria-controls')).toBe(details.id);
    expect(toggle.getAttribute('aria-expanded')).toBe('false');
    expect(getComputedStyle(details).visibility).toBe('hidden');

    fireEvent.click(toggle);
    expect(toggle.getAttribute('aria-expanded')).toBe('true');
    expect(getComputedStyle(details).visibility).toBe('visible');
    expect(screen.getByText('Index keys: {"x":1}')).toBeTruthy();

    fireEvent.click(toggle);
    await waitFor(() => expect(getComputedStyle(details).visibility).toBe('hidden'));
  });

  it('keeps the warning visible without a toggle when there are no details to expand', () => {
    render(<StatusAlerts migration={{ ...migration, warnings: [{
      code: 'unsuccessfulIndex',
      message: '',
      details: { namespace: 'shop.orders', indexName: 'order_idx', type: 'inconsistent' },
    }] }} />);

    expect(screen.getByText('Could not finalize index order_idx on shop.orders (inconsistent)')).toBeTruthy();
    expect(screen.queryByRole('button')).toBeNull();
  });

  it('shows warnings from other engines using their messages', () => {
    render(<StatusAlerts migration={{ ...migration, warnings: [{ code: 'otherWarning', message: 'Review the destination.' }] }} />);

    expect(screen.getByRole('alert').textContent).toContain('Review the destination.');
  });

  it('renders no alerts when there are no status messages or warnings', () => {
    render(<StatusAlerts migration={migration} />);
    expect(screen.queryByRole('alert')).toBeNull();
  });
});
