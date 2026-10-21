import { useMemo } from 'react';
import { Box } from '@mantine/core';
import { formatJSON } from '../utils/rawJson';

interface RawRecordViewProps {
  raw: string;
}

// Highlighting a record is a regular expression pass over its whole text, which costs real time
// for multi-megabyte records. Doing it here, rather than in DetailPane's render body, means it
// runs only while the Raw JSON tab is shown and again only when the record changes, not on every
// keystroke in the tag or comment fields. It can still throw (a string with millions of escape
// sequences overflows the regexp stack); the PanelBoundary around the tab then shows the plain text.
export function RawRecordView({ raw }: RawRecordViewProps) {
  const html = useMemo(() => formatJSON(raw), [raw]);
  return (
    <Box
      ff="monospace"
      style={{ fontSize: 12, lineHeight: 1.5, whiteSpace: 'pre-wrap', wordBreak: 'break-all' }}
      dangerouslySetInnerHTML={{ __html: html }}
    />
  );
}
