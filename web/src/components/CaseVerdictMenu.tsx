import { useRef, useState, type ReactElement, type RefObject } from 'react';
import { Menu, type FloatingPosition } from '@mantine/core';
import { IconAlertTriangle, IconCheck, IconEyeOff, IconRestore } from '@tabler/icons-react';
import type { CaseDecision } from '../api/types';
import { CASE_CONFIRMATIONS, CASE_DISMISSAL_REASONS, sameCaseDecision } from '../utils/caseDecision';

interface CaseVerdictMenuProps {
  // The event's current decision, if it has one.
  decision?: CaseDecision;
  // Called with the chosen decision, or null to withdraw the current one;
  // choosing the current decision again changes nothing.
  onChange: (decision: CaseDecision | null) => void;
  // The button that opens the menu, given the ref Escape returns the focus to.
  children: (buttonRef: RefObject<HTMLButtonElement>) => ReactElement;
  position?: FloatingPosition;
  // A Case item clips its content, so its menu sits in a portal.
  withinPortal?: boolean;
}

const capitalize = (text: string) => text.charAt(0).toUpperCase() + text.slice(1);

// An analyst's human verdict on an event: confirm it as malicious or
// suspicious, dismiss it with a reason, or withdraw the current decision. By
// default the dropdown stays in the DOM of its button: the narrow layout's
// evidence dialog sits above Mantine's portals.
export function CaseVerdictMenu({
  decision,
  onChange,
  children,
  position = 'top-end',
  withinPortal = false,
}: CaseVerdictMenuProps) {
  const [opened, setOpened] = useState(false);
  const buttonRef = useRef<HTMLButtonElement>(null!);
  const choose = (next: CaseDecision | null) => {
    if (next && sameCaseDecision(next, decision)) return;
    onChange(next);
  };
  const item = (option: CaseDecision, label: string, text: string) => {
    const current = sameCaseDecision(option, decision);
    return (
      <Menu.Item
        key={`${option.disposition}:${option.reason}`}
        aria-label={label}
        aria-current={current || undefined}
        leftSection={current
          ? <IconCheck size={14} />
          : option.disposition === 'confirmed' ? <IconAlertTriangle size={14} /> : <IconEyeOff size={14} />}
        onClick={() => choose(option)}
      >
        {text}
      </Menu.Item>
    );
  };

  return (
    <Menu
      opened={opened}
      onChange={setOpened}
      position={position}
      shadow="md"
      width={245}
      withinPortal={withinPortal}
      closeOnEscape={false}
      returnFocus={false}
      transitionProps={{ duration: 0 }}
    >
      <Menu.Target>{children(buttonRef)}</Menu.Target>
      {/* Escape closes this and goes no further: useKeyboard would close the
          details, and the evidence dialog itself (see QuickTags). */}
      <Menu.Dropdown
        onKeyDown={(keyEvent) => {
          if (keyEvent.key !== 'Escape') return;
          keyEvent.stopPropagation();
          setOpened(false);
          buttonRef.current?.focus();
        }}
      >
        <Menu.Label>Confirm as…</Menu.Label>
        {CASE_CONFIRMATIONS.map(({ value, label }) => item(
          { disposition: 'confirmed', reason: value },
          `Confirm as ${label}`,
          capitalize(label),
        ))}
        <Menu.Divider />
        <Menu.Label>Dismiss as…</Menu.Label>
        {CASE_DISMISSAL_REASONS.map(({ value, label }) => item(
          { disposition: 'dismissed', reason: value },
          `Dismiss as ${label}`,
          label,
        ))}
        {decision && (
          <>
            <Menu.Divider />
            <Menu.Item leftSection={<IconRestore size={14} />} onClick={() => choose(null)}>
              {decision.disposition === 'dismissed' ? 'Restore to case' : 'Withdraw confirmation'}
            </Menu.Item>
          </>
        )}
      </Menu.Dropdown>
    </Menu>
  );
}
