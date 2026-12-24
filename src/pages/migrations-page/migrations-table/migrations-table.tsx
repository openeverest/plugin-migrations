import WarningAmberIcon from '@mui/icons-material/WarningAmber';
import { Table, TableBody, TableCell, TableContainer, TableHead, TableRow, Tooltip, Typography, Paper, Stack } from '@mui/material';
import type { Migration } from '../../../api/migrations.types';
import { PhaseChip } from '../../../components/phase-chip/phase-chip';
import { engineLabel } from '../../../engines';
import { endpointLabel } from '../../../utils/endpoint.utils';
import { formatDateTime, formatIndexWarning, formatRelativeTime } from '../../../utils/format.utils';
import { MigrationProgressCell } from '../migration-progress-cell/migration-progress-cell';
import { Messages } from '../migrations-page.messages';

interface MigrationsTableProps {
  migrations: Migration[];
  onOpen: (id: string) => void;
}

const WarningCount = ({ migration }: { migration: Migration }) => {
  const count = migration.warnings.length + (migration.omittedWarnings ?? 0);
  if (!count) return null;

  const label = Messages.warningCount(count);
  const first = migration.warnings[0];
  const summary = first && formatIndexWarning(first);

  return (
    <Tooltip title={summary ? Messages.warningPreview(label, summary) : label} placement="top" describeChild>
      <Typography
        component="span"
        role="img"
        aria-label={label}
        tabIndex={0}
        variant="caption"
        color="warning.dark"
        sx={{ display: 'inline-flex', alignItems: 'center', gap: 0.5, fontWeight: 'fontWeightMedium' }}
      >
        <WarningAmberIcon sx={{ fontSize: 18 }} />
        {count}
      </Typography>
    </Tooltip>
  );
};

export const MigrationsTable = ({ migrations, onOpen }: MigrationsTableProps) => (
  <TableContainer component={Paper} variant="outlined">
    <Table size="small">
      <TableHead>
        <TableRow>
          <TableCell>{Messages.columns.name}</TableCell>
          <TableCell>{Messages.columns.engine}</TableCell>
          <TableCell>{Messages.columns.endpoints}</TableCell>
          <TableCell>{Messages.columns.phase}</TableCell>
          <TableCell>{Messages.columns.progress}</TableCell>
          <TableCell>{Messages.columns.created}</TableCell>
        </TableRow>
      </TableHead>
      <TableBody>
        {migrations.map((migration) => (
          <TableRow
            key={migration.id}
            hover
            tabIndex={0}
            onClick={() => onOpen(migration.id)}
            onKeyDown={(event) => {
              if (event.key === 'Enter') onOpen(migration.id);
            }}
            sx={{ cursor: 'pointer' }}
          >
            <TableCell>
              <Typography variant="body2" sx={{ fontWeight: 'fontWeightMedium' }}>
                {migration.name}
              </Typography>
            </TableCell>
            <TableCell>{engineLabel(migration.engine)}</TableCell>
            <TableCell>{Messages.endpoints(endpointLabel(migration.source), endpointLabel(migration.target))}</TableCell>
            <TableCell>
              <Stack direction="row" spacing={1} alignItems="center">
                <PhaseChip phase={migration.phase} />
                <WarningCount migration={migration} />
              </Stack>
            </TableCell>
            <TableCell>
              <MigrationProgressCell migration={migration} />
            </TableCell>
            <TableCell>
              <Tooltip title={formatDateTime(migration.createdAt)}>
                <span>{formatRelativeTime(migration.createdAt)}</span>
              </Tooltip>
            </TableCell>
          </TableRow>
        ))}
      </TableBody>
    </Table>
  </TableContainer>
);
