import { Menu } from '@mantine/core';
import { AnchoredMenu } from './AnchoredMenu';

// An account was chosen in a table of the System view, at this point of the
// window.
export type SystemUserHandler = (account: string, at: { x: number; y: number }) => void;

// A section of the System view that can be narrowed to one account, as the
// menu of an account names it.
export interface SystemUserTarget {
  section: string;
  label: string;
}

// The ways from an account to its traces in the other sections of a system:
// each narrows the system to the account and opens that section.
export function SystemUserMenu({
  account,
  x,
  y,
  targets,
  onChoose,
  onClose,
}: {
  account: string;
  x: number;
  y: number;
  targets: SystemUserTarget[];
  // The section to open, narrowed to the account.
  onChoose: (section: string) => void;
  onClose: () => void;
}) {
  return (
    <AnchoredMenu x={x} y={y} onClose={onClose}>
      <Menu.Label>{account}</Menu.Label>
      {targets.map((target) => (
        <Menu.Item key={target.section} onClick={() => onChoose(target.section)}>
          {target.label}
        </Menu.Item>
      ))}
    </AnchoredMenu>
  );
}
