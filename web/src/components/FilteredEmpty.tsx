import { Box, Button, Text } from '@mantine/core';

// What an empty table says: that nothing matches, which filters narrow the
// view, and a way to clear them. An analyst who set a filter in another
// section, or a while ago, sees here why the table is empty.
export function FilteredEmpty({
  message,
  filters,
  onClear,
}: {
  // What is missing, such as "No process matches."
  message: string;
  // The filters that narrow the view, each as a short phrase.
  filters: string[];
  onClear?: () => void;
}) {
  return (
    <Box p="md" role="status">
      <Text size="sm" fw={600}>{message}</Text>
      {filters.length > 0 ? (
        <>
          <Text size="sm" c="dimmed" mt={4}>
            {filters.length === 1 ? 'One filter narrows' : `${filters.length} filters narrow`} this view:{' '}
            {filters.join(', ')}.
          </Text>
          {onClear ? (
            <Button size="compact-xs" variant="default" mt={8} onClick={onClear}>
              {filters.length === 1 ? 'Clear the filter' : 'Clear the filters'}
            </Button>
          ) : null}
        </>
      ) : null}
    </Box>
  );
}
