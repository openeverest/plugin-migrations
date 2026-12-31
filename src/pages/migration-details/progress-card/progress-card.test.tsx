import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it } from 'vitest';
import type { Migration } from '../../../api/migrations.types';
import { formatDateTime, formatDuration } from '../../../utils/format.utils';
import { Messages } from '../migration-details.messages';
import { ProgressCard } from './progress-card';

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
  progress: { bytesTotal: 100, bytesCopied: 100, lagSeconds: 91, eventsApplied: 8, readyForCutover: false },
  allowedActions: ['delete'],
};

afterEach(cleanup);

describe('ProgressCard completion history', () => {
  it('shows recorded completion time while keeping completed lag inapplicable', () => {
    const completedAt = '2026-12-10T12:05:00Z';
    const { rerender } = render(<ProgressCard migration={{ ...migration, completedAt }} />);
    expect(screen.getByText(Messages.progress.completedAt)).toBeTruthy();
    expect(screen.getByText(formatDateTime(completedAt))).toBeTruthy();
    expect(screen.queryByText(formatDuration(migration.progress.lagSeconds))).toBeNull();

    rerender(<ProgressCard migration={migration} />);
    expect(screen.queryByText(Messages.progress.completedAt)).toBeNull();
    expect(screen.queryByText(formatDateTime(completedAt))).toBeNull();
  });

  it('keeps replication lag visible and completion time hidden for an active migration', () => {
    render(<ProgressCard migration={{ ...migration, phase: 'replicating', completedAt: '2026-12-10T12:05:00Z' }} />);
    expect(screen.getByText(formatDuration(migration.progress.lagSeconds))).toBeTruthy();
    expect(screen.queryByText(Messages.progress.completedAt)).toBeNull();
  });
});
