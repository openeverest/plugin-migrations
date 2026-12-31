import { useEffect, useId, useState } from 'react';
import CheckIcon from '@mui/icons-material/Check';
import ContentCopyIcon from '@mui/icons-material/ContentCopyOutlined';
import ExpandMoreIcon from '@mui/icons-material/ExpandMore';
import { Alert, ButtonBase, Collapse, IconButton, Stack, Tooltip, Typography } from '@mui/material';
import type { Migration, MigrationWarning } from '../../../api/migrations.types';
import { formatIndexWarning } from '../../../utils/format.utils';
import { readRecord } from '../../../utils/guards.utils';
import { Messages } from '../migration-details.messages';
import type { PhaseAnnotation } from '../migration-details.types';

interface StatusAlertsProps {
  migration: Migration;
  annotation?: PhaseAnnotation;
}

const CopyWarning = ({ text }: { text: string }) => {
  const [feedback, setFeedback] = useState<'copied' | 'copyFailed'>();
  const [showHint, setShowHint] = useState(false);

  useEffect(() => {
    if (!feedback) return;

    const timer = setTimeout(() => setFeedback(undefined), 2500);
    return () => clearTimeout(timer);
  }, [feedback]);

  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text);
      setFeedback('copied');
    } catch {
      setFeedback('copyFailed');
    }
  };

  return (
    <Tooltip
      title={Messages.warnings[feedback ?? 'copy']}
      placement="top"
      open={showHint || !!feedback}
      onOpen={() => setShowHint(true)}
      onClose={() => setShowHint(false)}
    >
      <IconButton aria-label={Messages.warnings.copy} size="small" color="inherit" onClick={copy} sx={{ my: -0.5 }}>
        {feedback === 'copied' ? <CheckIcon fontSize="small" /> : <ContentCopyIcon fontSize="small" />}
      </IconButton>
    </Tooltip>
  );
};

const WarningAlert = ({ warning }: { warning: MigrationWarning }) => {
  const [expanded, setExpanded] = useState(false);
  const detailsId = useId();
  const details = warning.code === 'unsuccessfulIndex' ? warning.details : undefined;
  const title = formatIndexWarning(warning);
  const keys = details && readRecord(details, 'keys');

  const keyText = keys && Messages.warnings.indexKeys(JSON.stringify(keys));
  const indexKeys = keyText && <Typography variant="body2">{keyText}</Typography>;

  if (!title) {
    const fallback = warning.code === 'unsuccessfulIndex' ? Messages.warnings.unsuccessfulIndex : warning.code;
    return <Alert severity="warning">{warning.message || fallback}{indexKeys}</Alert>;
  }

  if (!warning.message && !keys) return <Alert severity="warning">{title}</Alert>;

  return (
    <Alert
      severity="warning"
      sx={{
        display: 'grid',
        gridTemplateColumns: 'auto minmax(0, 1fr)',
        alignItems: 'center',
        '& .MuiAlert-message': { display: 'contents', overflowWrap: 'anywhere' },
      }}
    >
      <Stack direction="row" alignItems="center" spacing={1} sx={{ py: 1 }}>
        <ButtonBase
          aria-expanded={expanded}
          aria-controls={detailsId}
          onClick={() => setExpanded((open) => !open)}
          sx={{ flex: 1, justifyContent: 'space-between', gap: 1, textAlign: 'left' }}
        >
          <Typography component="span" variant="subtitle2">{title}</Typography>
          <ExpandMoreIcon fontSize="small" sx={{ transform: expanded ? 'rotate(180deg)' : undefined }} />
        </ButtonBase>
        <CopyWarning text={[title, warning.message, keyText].filter(Boolean).join('\n')} />
      </Stack>
      <Collapse id={detailsId} in={expanded} sx={{ gridColumn: 2 }}>
        <Stack spacing={0.5} sx={{ pb: 1 }}>
          {warning.message && <Typography variant="body2">{warning.message}</Typography>}
          {indexKeys}
        </Stack>
      </Collapse>
    </Alert>
  );
};

export const StatusAlerts = ({ migration, annotation }: StatusAlertsProps) => {
  const showMessage = migration.message !== '' && migration.message !== migration.error;
  if (!annotation && !showMessage && migration.error === '' && migration.warnings.length === 0 && !migration.omittedWarnings) return null;

  return (
    <Stack spacing={1}>
      {annotation && (
        <Alert severity={annotation === 'failed' ? 'error' : 'warning'}>{Messages.annotations[annotation]}</Alert>
      )}
      {migration.error !== '' && <Alert severity="error">{migration.error}</Alert>}
      {!!migration.omittedWarnings && (
        <Alert severity="warning">{Messages.warnings.omitted(migration.omittedWarnings)}</Alert>
      )}
      {migration.warnings.map((warning, index) => (
        <WarningAlert key={`${warning.code}-${index}`} warning={warning} />
      ))}
      {showMessage && <Alert severity="info">{migration.message}</Alert>}
    </Stack>
  );
};
