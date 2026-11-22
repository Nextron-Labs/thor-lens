import { Badge, Box, Group, ScrollArea, SimpleGrid, Stack, Text } from '@mantine/core';
import type { ScenarioAnnotationContext, ScenarioInfo, ScenarioLimits } from '../api/types';
import './WindowFrame.css';

const LIMIT_FIELDS: ReadonlyArray<[keyof ScenarioLimits, string]> = [
  ['max_runtime', 'Runtime'],
  ['max_steps', 'Max steps'],
  ['max_todos', 'Max todos'],
  ['max_llm_calls', 'LLM calls'],
  ['max_depth', 'Depth'],
  ['max_total_actions', 'Annotation actions'],
  ['skip_pattern_threshold', 'Skip threshold'],
];

// Wording from scenarios/README.md, "Existing annotation context".
const ANNOTATION_CONTEXT_TEXT: Record<ScenarioAnnotationContext, string> = {
  all: 'Human annotations and attributable annotations from other agent runs',
  human_only: 'Human tags and comments only',
  none: 'No existing free-form tags or comments',
};

// Missing, zero, or negative values use the runtime default.
function declaredLimit(limits: ScenarioLimits | undefined, field: keyof ScenarioLimits): string | null {
  const value = limits?.[field];
  if (typeof value === 'number') {
    return value > 0 ? String(value) : null;
  }
  return value || null;
}

// The Overview shows only what the server parsed from the scenario file.
export function ScenarioOverview({ scenario }: { scenario: ScenarioInfo }) {
  const goalCount = scenario.goal_count;

  return (
    <ScrollArea style={{ flex: 1 }} p="lg">
      <Stack gap="lg" maw={900}>
        <Box>
          <Group gap="xs" mb={6}>
            <Text size="lg" fw={650}>{scenario.name}</Text>
            <Badge size="sm" variant="light" color="forensicBlue">
              v{scenario.version}
            </Badge>
            {goalCount > 0 ? (
              <Badge size="sm" variant="light" color="gray">
                {goalCount} goal{goalCount === 1 ? '' : 's'}
              </Badge>
            ) : null}
            {scenario.starts_from_event ? (
              <Badge size="sm" variant="light" color="gray" tt="none">Starts from an event</Badge>
            ) : null}
          </Group>
          <Text size="sm" c="gray.2">
            {scenario.description || 'This scenario does not include a description.'}
          </Text>
          {scenario.starts_from_event ? (
            <Text size="xs" c="dimmed" mt={4}>
              Start Agent does not offer this scenario: start it with Investigate in the details of an event.
            </Text>
          ) : null}
        </Box>

        <Box>
          <Text size="xs" fw={600} c="dark.1" mb="xs">
            Safety limits
          </Text>
          <SimpleGrid cols={{ base: 2, sm: 4 }} spacing="sm">
            {LIMIT_FIELDS.map(([field, label]) => {
              const value = declaredLimit(scenario.limits, field);
              return (
                <Box key={field} className="lens-metric">
                  <Text size="xs" c="dimmed">{label}</Text>
                  {value ? (
                    <Text size="sm" fw={600}>{value}</Text>
                  ) : (
                    <Text size="sm" c="dimmed">Default</Text>
                  )}
                </Box>
              );
            })}
          </SimpleGrid>
          <Text size="xs" c="dimmed" mt="xs">
            Limits the scenario does not declare use the runtime defaults.
          </Text>
        </Box>

        <Box>
          <Text size="xs" fw={600} c="dark.1" mb="xs">
            Annotation context
          </Text>
          <Group gap="xs">
            <Badge variant="light" color="gray" tt="none">
              {scenario.annotation_context}
            </Badge>
            <Text size="sm" c="gray.2">
              {ANNOTATION_CONTEXT_TEXT[scenario.annotation_context]}
            </Text>
          </Group>
          <Text size="xs" c="dimmed" mt="xs">
            Existing tags and comments the model receives with each event.
          </Text>
        </Box>

        <Box>
          <Text size="xs" fw={600} c="dark.1" mb="xs">
            Possible outputs
          </Text>
          {/* Adapted from docs/agents/scenarios.md, "Structured assessment lifecycle".
              The engine applies the gate (analysisMutationAllowed); the scenario cannot change it. */}
          <Stack gap={4}>
            <Text size="sm" c="gray.2">
              Every completed decision of a non-dry run is stored as a structured assessment.
            </Text>
            <Text size="sm" c="gray.2">
              Only a malicious or suspicious result with confidence of at least 0.7 and medium,
              high, or critical severity may add tags, comments, or bookmarks. Other decisions
              remain assessment-only.
            </Text>
          </Stack>
          <Text size="xs" c="dimmed" mt="xs">
            Dry runs are available for scenario testing, but still perform the full investigation and use model tokens.
          </Text>
        </Box>

        <Box>
          <Text size="xs" fw={600} c="dark.1" mb={4}>
            File
          </Text>
          <Text size="xs" ff="monospace" c="dimmed">{scenario.path}</Text>
        </Box>
      </Stack>
    </ScrollArea>
  );
}
