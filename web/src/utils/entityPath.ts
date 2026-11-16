// The path an event's entity names, for the filename and location pivots and
// for a path exclusion. An entity is often more than a path:
//   - a command line: `C:\WINDOWS\system32\svchost.exe -k netsvcs`,
//     `"C:\Program Files\KeePass\KeePass.exe" --preload`, `/usr/sbin/sshd -D`;
//   - the summary of a detection, its parts joined by " · ":
//     `Sigma rule System Processes CLI Anomaly · \ctfmon.exe · /QuitInfo:`.
// The path is the first absolute one it names, which is a command line's
// program, preferring one that ends in a name. Command-line switches (/c,
// /QuitInfo:…, -k, --flag) are not paths. Unquoted Windows paths may contain
// spaces (`C:\Program Files (x86)\…\MicrosoftEdgeUpdate.exe`); POSIX paths
// continue past a space only into another directory (`/Library/Application
// Support/…`), because a space separates a POSIX command's arguments.

const PART_SEPARATOR = ' · ';

// Where an absolute path starts: a drive (C:\ or C:/), a UNC, device or NT
// path (\\server, \\?\, \??\), a rooted backslash path (\Windows), an
// environment variable (%SystemRoot%\), a URL, a home or relative POSIX path
// (~/, ./, ../), or a POSIX path of two or more names (/usr/bin, //server/).
// A single /name is a Windows switch.
const WINDOWS_ROOT = /^(?:[A-Za-z]:[\\/]|\\|%[^%\s]+%\\)/;
const URL_ROOT = /^[A-Za-z][A-Za-z0-9+.-]*:\/\//;
const POSIX_ROOT = /^(?:~\/|\.{1,2}\/|\/\/?[^/\s]+\/)/;

// A switch (-k, --flag, /c, /QuitInfo:…) and a shell operator (>, |, &&, =)
// end the path before them.
const SWITCH = /^(?:--?[^-\s]|\/[^/\s]*$)/;
const OPERATOR = /^(?:[|&<>=]|\d>)/;
// A path in a word ends at a quote, a list or command separator or a
// redirection; a POSIX path also ends at a query (`GET /x.php?t=1`).
const PATH_END = /["';|<>`]/;
const POSIX_PATH_END = /["';|<>`?#]/;
// A Windows path ends after a program or library name: the next word, or
// what follows a comma or parenthesis, is an argument
// (`rundll32.exe shell32.dll,Control_RunDLL`).
const PROGRAM_EXTENSION = String.raw`\.(?:exe|com|bat|cmd|dll|sys|scr|cpl|ocx|msi|ps1|vbs|js|hta)`;
const PROGRAM = new RegExp(`${PROGRAM_EXTENSION}$`, 'i');
const PROGRAM_THEN_ARGUMENT = new RegExp(`${PROGRAM_EXTENSION}(?=[,(])`, 'i');
// A name before = or : that a path may follow: APPDATA=C:\…, CmdLine:C:\…,
// --pid-file=/run/…. A drive letter is not one.
const KEY = /^[-\w][-\w().]+$/;
// A program named without a path, as in `cmd.exe /s /c "test.exe"`.
const FILE_NAME = /^[^\\/\s]+\.[A-Za-z0-9]{1,8}$/;

interface Token {
  text: string;
  quoted: boolean;
}

// Splits a part at whitespace; a quote at the start of a word holds the
// words up to its closing quote together.
function tokenize(part: string): Token[] {
  const tokens: Token[] = [];
  let index = 0;
  while (index < part.length) {
    if (/\s/.test(part[index])) {
      index += 1;
      continue;
    }
    const quote = part[index];
    const close = quote === '"' || quote === "'" ? part.indexOf(quote, index + 1) : -1;
    if (close > index) {
      tokens.push({ text: part.slice(index + 1, close), quoted: true });
      index = close + 1;
      continue;
    }
    let end = index;
    while (end < part.length && !/\s/.test(part[end])) end += 1;
    tokens.push({ text: part.slice(index, end), quoted: false });
    index = end;
  }
  return tokens;
}

type RootKind = 'windows' | 'url' | 'posix';

function rootKind(text: string): RootKind | null {
  if (WINDOWS_ROOT.test(text)) return 'windows';
  if (URL_ROOT.test(text)) return 'url';
  if (POSIX_ROOT.test(text)) return 'posix';
  return null;
}

// Where an absolute path starts in an unquoted word: at its start, after a
// systemd command prefix or a redirection (-/bin/sh, >/tmp/x.log), or after a
// name and = or :. An opening quote there is skipped.
function pathStart(text: string): { at: number; kind: RootKind } | null {
  const starts = [0, text.match(/^[-@+!<>]*/)![0].length];
  for (const separator of ['=', ':']) {
    const at = text.indexOf(separator);
    if (at > 0 && KEY.test(text.slice(0, at))) starts.push(at + 1);
  }
  for (const start of starts) {
    const at = text[start] === '"' || text[start] === "'" ? start + 1 : start;
    const kind = at < text.length ? rootKind(text.slice(at)) : null;
    if (kind) return { at, kind };
  }
  return null;
}

// Where the path that a word starts or continues ends in it. A comma that
// ends the word ends the path too.
function endOfPath(text: string, kind: RootKind): number {
  let end = text.search(kind === 'posix' ? POSIX_PATH_END : PATH_END);
  if (end < 0) end = text.endsWith(',') ? text.length - 1 : text.length;
  const program = PROGRAM_THEN_ARGUMENT.exec(text.slice(0, end));
  return program ? program.index + program[0].length : end;
}

// The words after tokens[index] that may continue a path in it: those up to
// a switch, an operator, a quoted word or another path.
function followingWords(tokens: Token[], index: number): string[] {
  const words: string[] = [];
  for (const { text, quoted } of tokens.slice(index + 1)) {
    if (quoted || SWITCH.test(text) || OPERATOR.test(text) || pathStart(text)?.at === 0) break;
    words.push(text);
  }
  return words;
}

// The path that starts at `at` in tokens[index], with the words that
// continue it. A Windows path takes the following words up to a program
// name; a POSIX path only those up to its last directory.
function pathFrom(tokens: Token[], index: number, at: number, kind: RootKind): string {
  const first = tokens[index].text.slice(at);
  const end = endOfPath(first, kind);
  let path = first.slice(0, end);
  if (end < first.length || kind === 'url') return path;
  let words = followingWords(tokens, index);
  if (kind === 'posix') {
    let directories = words.length;
    while (directories > 0 && !words[directories - 1].includes('/')) directories -= 1;
    words = words.slice(0, directories);
  }
  for (const word of words) {
    if (PROGRAM.test(path)) break;
    const wordEnd = endOfPath(word, kind);
    path += ` ${word.slice(0, wordEnd)}`;
    if (wordEnd < word.length) break;
  }
  return path;
}

// The absolute paths in one part of an entity, in order. A quoted word is a
// path when it starts like one; otherwise the words inside it are searched.
function absolutePaths(part: string): string[] {
  const tokens = tokenize(part);
  const paths: string[] = [];
  tokens.forEach((token, index) => {
    if (token.quoted) {
      if (rootKind(token.text)) paths.push(token.text);
      else paths.push(...absolutePaths(token.text));
      return;
    }
    const start = pathStart(token.text);
    if (start) paths.push(pathFrom(tokens, index, start.at, start.kind));
  });
  return paths;
}

// A relative Windows path, such as a registry key or a named pipe:
// `SYSTEM\ControlSet001\Services\oxhgad`, `PIPE_EVENTROOT\CIMV2SCM EVENT
// PROVIDER`.
function relativeWindowsPath(part: string): string {
  const tokens = tokenize(part);
  const index = tokens.findIndex((token) => (
    !token.quoted && token.text.includes('\\') && !SWITCH.test(token.text)
  ));
  return index < 0 ? '' : pathFrom(tokens, index, 0, 'windows');
}

function lastName(path: string): string {
  return path.slice(Math.max(path.lastIndexOf('/'), path.lastIndexOf('\\')) + 1);
}

// The path an entity names, or '' when it names none. Control characters at
// its end, such as the NUL a registry value may keep, are not part of it.
export function entityPath(entity: string): string {
  const parts = entity.replace(/[\s\p{Cc}]+$/u, '').trimStart().split(PART_SEPARATOR);
  let firstPath = '';
  for (const part of parts) {
    for (const path of absolutePaths(part)) {
      // A root alone (/, \\, \\?\) names nothing.
      if (!/[^\\/?.]/.test(path)) continue;
      if (lastName(path)) return path;
      firstPath ||= path;
    }
  }
  if (firstPath) return firstPath;
  for (const part of parts) {
    const path = relativeWindowsPath(part);
    if (path) return path;
  }
  if (parts.length > 1) return '';
  const tokens = tokenize(parts[0]);
  // A relative POSIX path, or one name below the root: dir/file, /init.
  if (tokens.length === 1 && /[\\/]/.test(tokens[0].text)) {
    const { text } = tokens[0];
    return SWITCH.test(text) && !/^\/[\w.+-]+$/.test(text) ? '' : text;
  }
  // A program named without a path.
  const program = tokens.find((token) => !SWITCH.test(token.text));
  return program && FILE_NAME.test(program.text) ? program.text : '';
}

// Whether an entity is a command line's arguments without its program, as
// THOR keeps the command line of some processes:
// `/QuitInfo:00000000000002B0;000000000000029C;` (ctfmon.exe). A command line
// starts with its program, so these start with a switch. A word in which a
// path starts (-/bin/sh, --pid-file=/run/x.pid) is not a switch.
export function onlyArguments(entity: string): boolean {
  const [first] = tokenize(entity);
  return Boolean(first) && !first.quoted && SWITCH.test(first.text) && !pathStart(first.text);
}
