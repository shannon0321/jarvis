// A shell command by its name ("npm test"), for a line that is read at a glance. It is made of names only: the program and
// the plain words after it up to the first option or file, then no more than names of files. A value never gets in, so
// nothing has to be masked: nothing an option or a script was given, no quoted text, no variable, no address, no hash or
// id. A line it does not understand has no name.

/** As much of a command as a folded range carries (proto.FoldCommandMax): a call reads the same before and after a reload. */
const COMMAND_MAX = 1000;

const HEREDOC = /<<-?[ \t]*(['"]?)(\w+)\1([^\n]*)\n[\s\S]*?(?:\n[ \t]*\2(?=\s|$)|$)/g;
const COMMENT = /^[ \t]*#[^\n]*/gm;
const PARENS = String.raw`\((?:[^()]|\((?:[^()]|\([^()]*\))*\))*\)?`;
/** One word of a shell line; quotes, substitutions, the items of an array and arithmetic in it. Read in one pass. */
const WORD = String.raw`(?:\\[\s\S]|"(?:\\[\s\S]|[^"\\])*"?|'[^']*'?|\x60[^\x60]*\x60?|[$=]${PARENS}|\(\([\s\S]*?(?:\)\)|$)|[^\s;&|()<>"'\\\x60])+`;
const TOKENS = new RegExp(String.raw`[<>]${PARENS}|\d*[<>]+&?[ \t]*(?:${WORD})?|(${WORD})|(\|\||&&|\(\)|[;&|()\n])`, "g");

/** The shell's own words that set the stage for a command, look one up or wait: they say nothing of the work. */
const STAGE = new Set(["cd", "pushd", "popd", "command", "echo", "printf", "export", "set", "unset", "source", ".", "alias", "true", "false", ":", "sleep", "wait", "exit",
  "return", "break", "continue", "shift", "trap", "umask", "ulimit", "local", "declare", "read", "for", "done", "fi", "test", "[", "[["]);
/** What stands before a command without being one, its own options and numbers with it. */
const BEFORE = new Set(["then", "do", "else", "elif", "if", "while", "until", "!", "{", "}", "time", "env", "sudo", "exec", "nohup", "nice", "timeout"]);
/** The options of those that take the next word: `env -u NAME`, `sudo -u user`. */
const BEFORE_GIVEN = /^(-[ugC]|--(unset|user|group|chdir))$/;
/** The folder a tool is told to work in, as `cd` before it. */
const FOLDER = new Set(["-C", "--prefix", "--cwd"]);

/** A program's name: no variable of the shell's, which are capitals, no arithmetic or pattern, and no `case`, whose labels read like commands. */
const PROGRAM = /^(?!(case|function|[A-Z_\d]+)$)[\w.][\w.-]*$/;
const PLAIN = /^[\p{L}\p{N}_./:+~*-]+$/u;
/** A URL, an account at a host, a host by its name or number. */
const ADDRESS = /:\/\/|@|^\d{1,3}(\.\d{1,3}){3}|\.(com|net|org|io|dev|cn|ai|co|cloud|local|internal|lan)(?=$|[:/])/i;
const FILE = /\.[a-z][a-z\d]{0,4}$/i;
/** After a word like these the next one may be the secret itself. */
const CREDENTIAL = /auth|login|pass|secret|token|credential|api.?key/i;
/** A hash, an id, a key: hex with a digit, a long run of letters and digits, or a shorter one with a letter between digits. */
const ID = /^(?=.*\d)[\da-f]{7,}$|[\da-f]{8}-[\da-f]{4}-|(?=[a-z]*\d)(?=\d*[a-z])[a-z\d]{12,}|(?=[a-z]*\d+[a-z]+\d)[a-z\d]{8,}/i;

const baseName = (path: string) => path.split("/").filter(Boolean).at(-1) ?? path;

/** The name of one simple command; "" for one that only sets the stage, undefined for one it cannot read. */
function nameOf(words: string[]): string | undefined {
  let at = 0;
  for (; at < words.length; at++) {
    if (/^\w+(=|\+=\()/.test(words[at])) continue; // a variable set for the command
    if (!BEFORE.has(words[at])) break;
    while (/^(-|[\d.]+[smhd]?$)/.test(words[at + 1] ?? "")) at += BEFORE_GIVEN.test(words[at + 1]) ? 2 : 1;
  }
  if (at >= words.length) return "";
  const program = baseName(words[at]);
  if (STAGE.has(program)) return "";
  if (!PROGRAM.test(program) || ID.test(program)) return undefined;
  const rest = words.slice(at + 1);
  if (/^(ba|z)?sh$/.test(program)) {
    const script = rest.findIndex((word) => /^-[a-z]*c$/.test(word)) + 1;
    if (script) return commandName((rest[script] ?? "").replace(/^(['"])([\s\S]*?)\1?$/, "$2")) || undefined;
  }
  const name = [program];
  let plain = !FILE.test(program), given = false; // `given`: the word before was an option, so this one may be its value
  for (let i = 0; i < rest.length; i++) {
    const word = rest[i], option = word.startsWith("-");
    if (FOLDER.has(word)) { i++; continue; }
    const file = FILE.test(word) && (!given || word.includes("/"));
    const shown = file || /^[/~]/.test(word) ? baseName(word) : word;
    const named = !option && PLAIN.test(word) && !ADDRESS.test(word) && !ID.test(shown);
    if (named && (plain || file)) name.push(shown);
    if (!named || file) plain = false; // after a script come its arguments, which can be anything
    if (CREDENTIAL.test(word)) break;
    given = option && !word.includes("=");
  }
  return name.join(" ");
}

/** The commands a shell line runs by their names, each once and in order ("npx tsc · npx vitest run src/lib"), with a "…"
 *  for what is past COMMAND_MAX. Of a pipe it is the first that does any work. "" when it only sets the stage, or holds a
 *  command that cannot be read. */
export function commandName(line: string): string {
  const cut = line.length >= COMMAND_MAX; // its last word may be half of one
  const text = (cut ? line.slice(0, COMMAND_MAX).replace(/\S*$/, "") : line).replace(HEREDOC, "$3\n").replace(COMMENT, "").replace(/\\\n/g, " ");
  const names = new Set<string>(), own = new Set<string>(); // `own`: functions of the line itself, which nobody knows by name
  let words: string[] = [], named = false;
  for (const [, word, mark] of [...text.matchAll(TOKENS), ["", "", "\n"]]) {
    if (word) words.push(word);
    if (!mark) continue;
    if (mark === "()") own.add(words.at(-1) ?? "");
    const name: string | undefined = named || mark === "()" ? "" : nameOf(words);
    if (name === undefined) return "";
    if (name && !own.has(name.split(" ")[0])) names.add(name);
    named = mark === "|" && (named || Boolean(name));
    words = [];
  }
  return names.size ? [...names].join(" · ") + (cut ? " …" : "") : "";
}
