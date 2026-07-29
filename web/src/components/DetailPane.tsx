import { useState, useCallback, useEffect } from 'react';
import {
  Box,
  Alert,
  Group,
  Text,
  Tabs,
  ActionIcon,
  TextInput,
  Textarea,
  Button,
  Badge,
  ScrollArea,
  CopyButton,
  Tooltip,
  Stack,
} from '@mantine/core';
import {
  IconX,
  IconCopy,
  IconCheck,
  IconStar,
  IconStarFilled,
  IconMessageCircle,
  IconRobot,
  IconUser,
} from '@tabler/icons-react';
import ReactMarkdown from 'react-markdown';
import type { Comment, EventDetail } from '../api/types';
import { formatEventTime } from '../utils/eventTime';

interface DetailPaneProps {
  event: EventDetail | null;
  tagInputRef: React.RefObject<HTMLInputElement>;
  onClose: () => void;
  onAddTag: (tag: string) => void;
  onRemoveTag: (tag: string) => void;
  onAddComment: (comment: string) => void;
  onToggleBookmark: () => void;
  onOpenContextMenu?: (event: EventDetail, position: { x: number; y: number }) => void;
}

const SUGGESTED_TAGS = [
  'suspicious',
  'benign',
  'IOC',
  'lateral-movement',
  'persistence',
  'exfiltration',
  'needs-review',
  'false-positive',
];

const AI_COMMENT_PREFIX = '[AI agent] ';

function getCommentPresentation(comment: Comment) {
  const isAI = comment.category === 'agent' || comment.comment.startsWith(AI_COMMENT_PREFIX);
  return {
    isAI,
    label: isAI ? 'AI agent' : 'Analyst',
    icon: isAI ? <IconRobot size={14} /> : <IconUser size={14} />,
    color: isAI ? 'forensicBlue' : 'forensicGreen',
    borderColor: isAI
      ? 'var(--mantine-color-forensicBlue-6)'
      : 'var(--mantine-color-forensicGreen-6)',
    background: isAI
      ? 'color-mix(in srgb, var(--mantine-color-forensicBlue-9) 30%, var(--mantine-color-dark-6))'
      : 'color-mix(in srgb, var(--mantine-color-forensicGreen-9) 28%, var(--mantine-color-dark-6))',
    text: comment.comment.startsWith(AI_COMMENT_PREFIX)
      ? comment.comment.slice(AI_COMMENT_PREFIX.length).trimStart()
      : comment.comment,
  };
}

// Get color for score value (0 = gray, higher = warmer colors)
// INFO (< 40) = green, NOTICE (40-59) = blue
function getScoreColor(score: number): string {
  if (score === 0) return 'dark.4';
  if (score < 40) return 'forensicGreen.4';  // INFO level
  if (score < 60) return 'forensicBlue.4';  // NOTICE level
  if (score < 70) return 'forensicYellow.4';
  if (score < 85) return 'forensicYellow.6';
  return 'forensicRed.5';
}

function getScoreLabel(score: number): string {
  if (score === 0) return 'No findings';
  if (score < 30) return 'Low';
  if (score < 50) return 'Moderate';
  if (score < 70) return 'Elevated';
  if (score < 85) return 'High';
  return 'Critical';
}

function syntaxHighlight(json: string): string {
  json = json.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
  return json.replace(
    /("(\\u[a-zA-Z0-9]{4}|\\[^u]|[^\\"])*"(\s*:)?|\b(true|false|null)\b|-?\d+(?:\.\d*)?(?:[eE][+-]?\d+)?)/g,
    (match) => {
      let cls = 'json-number';
      if (/^"/.test(match)) {
        cls = /:$/.test(match) ? 'json-key' : 'json-string';
      } else if (/true|false/.test(match)) {
        cls = 'json-boolean';
      } else if (/null/.test(match)) {
        cls = 'json-null';
      }
      return `<span class="${cls}">${match}</span>`;
    }
  );
}

function formatJSON(jsonStr: string | undefined): string {
  if (!jsonStr) return '<span class="json-null">null</span>';
  try {
    const obj = typeof jsonStr === 'string' ? JSON.parse(jsonStr) : jsonStr;
    return syntaxHighlight(JSON.stringify(obj, null, 2));
  } catch {
    return syntaxHighlight(jsonStr);
  }
}

function hasReferences(rawReferences: string | undefined): boolean {
  const value = rawReferences?.trim();
  if (!value) return false;

  try {
    const parsed: unknown = JSON.parse(value);
    if (parsed == null) return false;
    if (Array.isArray(parsed)) return parsed.length > 0;
    if (typeof parsed === 'object') {
      return Object.keys(parsed as Record<string, unknown>).length > 0;
    }
    if (typeof parsed === 'string') return parsed.trim().length > 0;
    return true;
  } catch {
    return true;
  }
}

function getDetailContent(event: EventDetail, tab: string): string {
  switch (tab) {
    case 'overview':
      return `Type: ${event.object_type}\nTime: ${formatEventTime(event)}\nTime Kind: ${event.time_kind}\nEntity: ${event.entity}\nObject ID: ${event.object_id}`;
    case 'subject':
      try {
        return JSON.stringify(JSON.parse(event.raw_object), null, 2);
      } catch {
        return event.raw_object;
      }
    case 'raw':
      return event.raw_record || '';
    case 'reasons':
      try {
        return JSON.stringify(JSON.parse(event.raw_reasons), null, 2);
      } catch {
        return event.raw_reasons || '';
      }
    case 'refs':
      try {
        return JSON.stringify(JSON.parse(event.raw_references), null, 2);
      } catch {
        return event.raw_references || '';
      }
    default:
      return '';
  }
}

export function DetailPane({
  event,
  tagInputRef,
  onClose,
  onAddTag,
  onRemoveTag,
  onAddComment,
  onToggleBookmark,
  onOpenContextMenu,
}: DetailPaneProps) {
  const [activeTab, setActiveTab] = useState<string | null>('overview');
  const [newTag, setNewTag] = useState('');
  const [newComment, setNewComment] = useState('');
  const referencesAvailable = hasReferences(event?.raw_references);
  const visibleActiveTab = activeTab === 'refs' && !referencesAvailable ? 'overview' : activeTab;

  useEffect(() => {
    if (activeTab === 'refs' && !referencesAvailable) {
      setActiveTab('overview');
    }
  }, [activeTab, referencesAvailable]);

  const handleContextMenu = useCallback(
    (e: React.MouseEvent) => {
      if (!event || !onOpenContextMenu) return;
      const target = e.target as HTMLElement;
      if (target.closest('input, textarea, [contenteditable="true"]')) {
        return;
      }
      e.preventDefault();
      onOpenContextMenu(event, { x: e.clientX, y: e.clientY });
    },
    [event, onOpenContextMenu]
  );

  const handleAddTag = () => {
    if (newTag.trim()) {
      onAddTag(newTag.trim());
      setNewTag('');
    }
  };

  const handleAddComment = () => {
    if (newComment.trim()) {
      onAddComment(newComment.trim());
      setNewComment('');
    }
  };

  if (!event) {
    return null;
  }

  const humanBookmarked = event.bookmark_categories?.includes('human') || false;
  const agentBookmarked = event.bookmark_categories?.includes('agent') || false;

  return (
    <Box
      onContextMenu={handleContextMenu}
      style={{
        display: 'flex',
        flexDirection: 'column',
        height: '100%',
        width: '100%',
        background: 'var(--mantine-color-dark-7)',
      }}
    >
      {/* Header */}
      <Box px="sm" py="xs" style={{ borderBottom: '1px solid var(--mantine-color-dark-5)' }}>
        <Group justify="space-between" align="flex-start">
          <Box style={{ flex: 1 }}>
            <Group gap="xs" align="center">
              {event.score > 0 && (
                <Badge 
                  size="md" 
                  variant="filled"
                  color={getScoreColor(event.score)}
                  style={{ fontWeight: 700 }}
                >
                  {Math.round(event.score)}
                </Badge>
              )}
              <Text size="sm" fw={600} lineClamp={2}>
                {event.title}
              </Text>
            </Group>
            <Text size="xs" c="dimmed" ff="monospace" mt={2}>
              {event.event_id}
            </Text>
          </Box>
          <ActionIcon variant="subtle" color="gray" size="sm" onClick={onClose}>
            <IconX size={16} />
          </ActionIcon>
        </Group>
      </Box>

      {/* Tabs */}
      <Tabs
        value={visibleActiveTab}
        onChange={setActiveTab}
        variant="default"
        styles={{
          root: { display: 'flex', flexDirection: 'column', flex: 1, minHeight: 0 },
          list: {
            background: 'var(--mantine-color-dark-6)',
            borderBottom: 'none',
          },
          tab: {
            fontSize: 11,
            padding: '6px 10px',
          },
          panel: {
            flex: 1,
            minHeight: 0,
          },
        }}
      >
        <Group justify="space-between" pr="xs">
          <Tabs.List>
            <Tabs.Tab value="overview">Overview</Tabs.Tab>
            <Tabs.Tab 
              value="comments"
              leftSection={<IconMessageCircle size={14} />}
              rightSection={
                event.comments && event.comments.length > 0 ? (
                  <Badge size="xs" variant="filled" color="forensicBlue" style={{ minWidth: 18, height: 18, padding: 0 }}>
                    {event.comments.length}
                  </Badge>
                ) : null
              }
            >
              Comments
            </Tabs.Tab>
            <Tabs.Tab value="subject">Subject</Tabs.Tab>
            <Tabs.Tab value="reasons">Reasons</Tabs.Tab>
            {referencesAvailable && <Tabs.Tab value="refs">Refs</Tabs.Tab>}
            <Tabs.Tab value="raw">Raw JSON</Tabs.Tab>
          </Tabs.List>

          <CopyButton value={getDetailContent(event, visibleActiveTab || 'overview')} timeout={2000}>
            {({ copied, copy }) => (
              <Tooltip label={copied ? 'Copied!' : 'Copy'} withArrow position="left">
                <ActionIcon
                  variant="subtle"
                  color={copied ? 'forensicGreen' : 'gray'}
                  size="sm"
                  onClick={copy}
                >
                  {copied ? <IconCheck size={14} /> : <IconCopy size={14} />}
                </ActionIcon>
              </Tooltip>
            )}
          </CopyButton>
        </Group>

        <Tabs.Panel value="overview">
          <ScrollArea h="100%" p="sm" scrollbarSize={6}>
            <Stack gap="xs">
              {event.score > 0 && (
                <Box 
                  p="xs" 
                  mb="xs"
                  style={{ 
                    background: 'var(--mantine-color-dark-6)', 
                    borderRadius: 'var(--mantine-radius-sm)',
                    borderLeft: `3px solid var(--mantine-color-${getScoreColor(event.score)})`,
                  }}
                >
                  <Group gap="sm">
                    <Badge 
                      size="lg" 
                      variant="filled"
                      color={getScoreColor(event.score)}
                      style={{ fontWeight: 700, fontSize: 14, minWidth: 42 }}
                    >
                      {Math.round(event.score)}
                    </Badge>
                    <Box>
                      <Text size="xs" fw={600}>{getScoreLabel(event.score)}</Text>
                      <Text size="xs" c="dimmed">Aggregated score from findings</Text>
                    </Box>
                  </Group>
                </Box>
              )}
              <DetailField label="Type" value={event.object_type} />
              <DetailField label="Time" value={formatEventTime(event)} />
              <DetailField label="Time Kind" value={event.time_kind} />
              {event.hostname && <DetailField label="Hostname" value={event.hostname} mono />}
              {event.level && <DetailField label="Level" value={event.level} />}
              <DetailField label="Entity" value={event.entity} />
              <DetailField label="Object ID" value={event.object_id} mono />
            </Stack>
          </ScrollArea>
        </Tabs.Panel>

        <Tabs.Panel value="comments">
          <Box style={{ display: 'flex', flexDirection: 'column', height: '100%' }}>
            <ScrollArea style={{ flex: 1 }} p="sm" scrollbarSize={6}>
              {event.comments && event.comments.length > 0 ? (
                <Stack gap="md">
                  {event.comments.map((comment) => {
                    const presentation = getCommentPresentation(comment);
                    return (
                      <Box
                        key={comment.id}
                        p="sm"
                        style={{
                          background: presentation.background,
                          borderRadius: 'var(--mantine-radius-sm)',
                          borderLeft: `3px solid ${presentation.borderColor}`,
                          boxShadow: 'inset 0 0 0 1px rgba(255, 255, 255, 0.03)',
                        }}
                      >
                        <Group justify="space-between" mb="xs" align="center">
                          <Group gap="xs">
                            <Badge
                              size="sm"
                              variant="light"
                              color={presentation.color}
                              leftSection={presentation.icon}
                              styles={{ section: { display: 'flex', alignItems: 'center' } }}
                            >
                              {presentation.label}
                            </Badge>
                            <Text size="xs" c="dimmed" ff="monospace">
                              #{comment.id}
                            </Text>
                          </Group>
                          <Text size="xs" c="dimmed">
                            {new Date(comment.created_at).toLocaleString()}
                          </Text>
                        </Group>
                        <Box
                          style={{
                            fontSize: 13,
                            lineHeight: 1.6,
                            color: 'var(--mantine-color-gray-0)',
                          }}
                        >
                          <ReactMarkdown
                            components={{
                              p: ({ children }) => <Text size="sm" mb="xs" style={{ marginTop: 0 }}>{children}</Text>,
                              h1: ({ children }) => <Text size="lg" fw={700} mb="xs" mt="md">{children}</Text>,
                              h2: ({ children }) => <Text size="md" fw={600} mb="xs" mt="md">{children}</Text>,
                              h3: ({ children }) => <Text size="sm" fw={600} mb="xs" mt="md">{children}</Text>,
                              ul: ({ children }) => <Box component="ul" style={{ marginLeft: 16, marginTop: 4, marginBottom: 8 }}>{children}</Box>,
                              ol: ({ children }) => <Box component="ol" style={{ marginLeft: 16, marginTop: 4, marginBottom: 8 }}>{children}</Box>,
                              li: ({ children }) => <Text component="li" size="sm" mb={2}>{children}</Text>,
                              code: ({ children }) => (
                                <Box
                                  component="code"
                                  p="2px 4px"
                                  style={{
                                    background: 'var(--mantine-color-dark-5)',
                                    borderRadius: 'var(--mantine-radius-xs)',
                                    fontSize: 12,
                                    fontFamily: 'monospace',
                                  }}
                                >
                                  {children}
                                </Box>
                              ),
                              pre: ({ children }) => (
                                <Box
                                  component="pre"
                                  p="xs"
                                  mb="xs"
                                  style={{
                                    background: 'var(--mantine-color-dark-5)',
                                    borderRadius: 'var(--mantine-radius-xs)',
                                    overflow: 'auto',
                                    fontSize: 11,
                                    fontFamily: 'monospace',
                                  }}
                                >
                                  {children}
                                </Box>
                              ),
                              blockquote: ({ children }) => (
                                <Box
                                  pl="sm"
                                  ml="sm"
                                  style={{
                                    borderLeft: `3px solid ${presentation.borderColor}`,
                                    fontStyle: 'italic',
                                  }}
                                >
                                  {children}
                                </Box>
                              ),
                              a: ({ children, href }) => (
                                <Text
                                  component="a"
                                  href={href}
                                  target="_blank"
                                  rel="noopener noreferrer"
                                  c={presentation.color}
                                  style={{ textDecoration: 'underline' }}
                                >
                                  {children}
                                </Text>
                              ),
                              strong: ({ children }) => <Text component="strong" fw={600}>{children}</Text>,
                              em: ({ children }) => <Text component="em" fs="italic">{children}</Text>,
                            }}
                          >
                            {presentation.text}
                          </ReactMarkdown>
                        </Box>
                      </Box>
                    );
                  })}
                </Stack>
              ) : (
                <Box
                  p="xl"
                  style={{
                    display: 'flex',
                    flexDirection: 'column',
                    alignItems: 'center',
                    justifyContent: 'center',
                    minHeight: 200,
                    color: 'var(--mantine-color-dark-3)',
                  }}
                >
                  <IconMessageCircle size={48} style={{ marginBottom: 16, opacity: 0.3 }} />
                  <Text size="sm" c="dimmed">
                    No comments yet
                  </Text>
                </Box>
              )}
            </ScrollArea>
            
            {/* Comment input */}
            <Box
              p="sm"
              style={{
                borderTop: '1px solid var(--mantine-color-dark-5)',
                background: 'var(--mantine-color-dark-7)',
              }}
            >
              <Stack gap="xs">
                <Textarea
                  placeholder="Add a comment (markdown supported)..."
                  size="xs"
                  value={newComment}
                  onChange={(e) => setNewComment(e.target.value)}
                  minRows={2}
                  maxRows={6}
                  autosize
                  style={{ flex: 1 }}
                />
                <Group justify="flex-end">
                  <Button
                    size="xs"
                    variant="filled"
                    color="forensicBlue"
                    onClick={handleAddComment}
                    disabled={!newComment.trim()}
                  >
                    Add Comment
                  </Button>
                </Group>
              </Stack>
            </Box>
          </Box>
        </Tabs.Panel>

        <Tabs.Panel value="subject">
          <ScrollArea h="100%" p="sm" scrollbarSize={6}>
            <Box
              ff="monospace"
              style={{ fontSize: 10, lineHeight: 1.4, whiteSpace: 'pre-wrap', wordBreak: 'break-all' }}
              dangerouslySetInnerHTML={{ __html: formatJSON(event.raw_object) }}
            />
          </ScrollArea>
        </Tabs.Panel>

        <Tabs.Panel value="reasons">
          <ScrollArea h="100%" p="sm" scrollbarSize={6}>
            <Box
              ff="monospace"
              style={{ fontSize: 10, lineHeight: 1.4, whiteSpace: 'pre-wrap', wordBreak: 'break-all' }}
              dangerouslySetInnerHTML={{ __html: formatJSON(event.raw_reasons) }}
            />
          </ScrollArea>
        </Tabs.Panel>

        {referencesAvailable && (
          <Tabs.Panel value="refs">
            <ScrollArea h="100%" p="sm" scrollbarSize={6}>
              <Box
                ff="monospace"
                style={{ fontSize: 10, lineHeight: 1.4, whiteSpace: 'pre-wrap', wordBreak: 'break-all' }}
                dangerouslySetInnerHTML={{ __html: formatJSON(event.raw_references) }}
              />
            </ScrollArea>
          </Tabs.Panel>
        )}

        <Tabs.Panel value="raw">
          <ScrollArea h="100%" p="sm" scrollbarSize={6}>
            {event.raw_record ? (
              <Box
                ff="monospace"
                style={{ fontSize: 10, lineHeight: 1.4, whiteSpace: 'pre-wrap', wordBreak: 'break-all' }}
                dangerouslySetInnerHTML={{ __html: formatJSON(event.raw_record) }}
              />
            ) : (
              <Alert color="gray" variant="light">
                Raw JSON is not available for this legacy case. Re-import the original log to preserve complete records.
              </Alert>
            )}
          </ScrollArea>
        </Tabs.Panel>
      </Tabs>

      {/* Annotation controls */}
      <Box px="sm" py="xs" style={{ borderTop: '1px solid var(--mantine-color-dark-5)' }}>
        <Group gap="xs" mb="xs">
          <TextInput
            ref={tagInputRef}
            placeholder="Add tag..."
            size="xs"
            value={newTag}
            onChange={(e) => setNewTag(e.target.value)}
            onKeyDown={(e) => e.key === 'Enter' && handleAddTag()}
            style={{ flex: 1 }}
          />
          <Button size="xs" variant="filled" color="forensicBlue" onClick={handleAddTag}>
            Add
          </Button>
          {agentBookmarked && (
            <Tooltip label="Bookmarked by AI">
              <Badge size="sm" variant="light" color="forensicBlue" leftSection={<IconRobot size={12} />}>
                AI
              </Badge>
            </Tooltip>
          )}
          <Tooltip label={humanBookmarked ? 'Remove your bookmark' : 'Bookmark as analyst'}>
            <ActionIcon
              variant={humanBookmarked ? 'filled' : 'subtle'}
              color={humanBookmarked ? 'forensicGreen' : 'gray'}
              size="md"
              onClick={onToggleBookmark}
              aria-label={humanBookmarked ? 'Remove human bookmark' : 'Add human bookmark'}
            >
              {humanBookmarked ? <IconStarFilled size={16} /> : <IconStar size={16} />}
            </ActionIcon>
          </Tooltip>
        </Group>

        {/* Existing tags */}
        {event.tags && event.tags.length > 0 && (
          <Group gap={4} mb="xs">
            {event.tags.map((tag) => (
              <Badge
                key={tag}
                size="sm"
                variant="light"
                color="gray"
                rightSection={
                  <ActionIcon
                    size="xs"
                    variant="transparent"
                    color="gray"
                    onClick={() => onRemoveTag(tag)}
                  >
                    <IconX size={10} />
                  </ActionIcon>
                }
              >
                {tag}
              </Badge>
            ))}
          </Group>
        )}

        {/* Suggested tags */}
        <Group gap={4}>
          {SUGGESTED_TAGS.filter((t) => !event.tags?.includes(t)).map((tag) => (
            <Badge
              key={tag}
              size="xs"
              variant="outline"
              color="gray"
              style={{ cursor: 'pointer', borderStyle: 'dashed' }}
              onClick={() => onAddTag(tag)}
            >
              {tag}
            </Badge>
          ))}
        </Group>
      </Box>
    </Box>
  );
}

function DetailField({ label, value, mono }: { label: string; value: string; mono?: boolean }) {
  return (
    <Box>
      <Text size="xs" c="dimmed" fw={500}>
        {label}
      </Text>
      <Text
        size="xs"
        ff={mono ? 'monospace' : undefined}
        style={{ wordBreak: 'break-all' }}
      >
        {value}
      </Text>
    </Box>
  );
}
