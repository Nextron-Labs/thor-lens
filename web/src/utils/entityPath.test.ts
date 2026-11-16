import { describe, expect, it } from 'vitest';
import { onlyArguments } from './entityPath';

describe('onlyArguments', () => {
  it.each<[string, boolean]>([
    ['/QuitInfo:00000000000002B0;000000000000029C; ', true],
    ['/2', true],
    ['-k netsvcs -p', true],
    ['--user', true],
    ['-bash', true],
    // A command line starts with its program.
    ['/usr/sbin/sshd -D', false],
    ['"C:\\WINDOWS\\System32\\Taskmgr.exe" /2', false],
    ['cmd.exe /s /c "test.exe"', false],
    // A path starts in these words.
    ['-/bin/sh', false],
    ['--pid-file=/run/x.pid', false],
    ['"/2"', false],
    ['', false],
  ])('%j: %s', (entity, expected) => {
    expect(onlyArguments(entity)).toBe(expected);
  });
});
