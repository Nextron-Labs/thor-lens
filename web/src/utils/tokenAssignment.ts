export type Shell = 'posix' | 'powershell';

// The command that puts the token into the environment of a shell, quoted so
// that the shell passes any token on unchanged.
export function tokenAssignment(shell: Shell, variable: string, token: string): string {
  return shell === 'powershell'
    ? `$env:${variable} = '${token.replace(/'/g, "''")}'`
    : `export ${variable}='${token.replace(/'/g, "'\\''")}'`;
}
