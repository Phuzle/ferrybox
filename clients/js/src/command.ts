// Runs a command and streams its output, on this machine or inside a Docker
// container. The output counts only if the command started and exited with
// status 0: anything else throws, so a short dump is never committed.
import { spawn } from "node:child_process";

/** A command, as an argument list. It is never read as shell text. */
export interface Command {
  /** The program and its arguments. Other users can see them in `ps`: no passwords here. */
  argv: string[];
  /** Run it inside this running container, with `docker exec`. The container needs `sh`. */
  container?: string;
  /** The folder to run in. */
  cwd?: string;
  /** Extra environment variables. In a container they are passed by name, so no value shows in `ps`. */
  env?: Record<string, string>;
}

export type CommandErrorCode =
  /** The command could not be started: not installed, or no Docker. */
  | "COMMAND_NOT_FOUND"
  /** It exited with a status other than 0, or a signal ended it. */
  | "COMMAND_FAILED"
  /** The caller stopped it. */
  | "COMMAND_STOPPED"
  /** The database's dump tool is not installed where the preset runs. */
  | "TOOL_MISSING"
  /** The dump tool is older than the server. */
  | "TOOL_TOO_OLD"
  /** The tool reported success, but the dump has no proper end. */
  | "DUMP_INCOMPLETE"
  /** The tool reported success, but the dump holds nothing. */
  | "DUMP_EMPTY";

export class CommandError extends Error {
  constructor(
    message: string,
    readonly code: CommandErrorCode,
    /** The exit status, if the command ran and exited. */
    readonly exitCode?: number,
    /** The end of what it wrote to stderr, with secrets removed. */
    readonly stderr = "",
  ) {
    super(message);
    this.name = "CommandError";
  }
}

/**
 * Runs "$@" and ends it when standard input closes. A killed `docker exec` or
 * ssh leaves its command running on the other side; the closed input is the
 * one signal that always arrives there. Exits with the command's own status
 * (128 + n if signal n ended it).
 *
 * No process may be left behind to die of a signal. In a container it would
 * become a child of PID 1, and a PostgreSQL server running as PID 1 takes that
 * for a crash of its own and restarts every connection. So the guard waits
 * for its watcher, and the watcher ends a process tree from its leaves up:
 * each parent is still there to collect its children. A process is stopped
 * (SIGSTOP) before its children are looked up and goes on after the signal:
 * otherwise it could start one more in between, which nobody would find again
 * once its parent is gone. One that does not stop in time gets its TERM in a
 * later round. The tree is read from /proc; without one (macOS) only the
 * command itself is ended.
 */
export const GUARD_SCRIPT = `command -v "$1" >/dev/null 2>&1 || { echo "ferrybox: command not found" >&2; exit 127; }
exec 3<&0
"$@" </dev/null 3<&- &
p=$!
kids() {
  for s in /proc/[0-9]*/stat; do
    read -r l <"$s" || continue
    case "\${l##*) }" in Z*) ;; ?" $1 "*) s=\${s#/proc/}; echo "\${s%/stat}" ;; esac
  done
}
stopped() {
  read -r l <"/proc/$1/stat" || return 0
  case "\${l##*) }" in [TtZX]*) ;; *) return 1 ;; esac
}
end() {
  kill -STOP "$2"
  n=0
  until stopped "$2" || [ "$n" -ge 200 ]; do n=$((n + 1)); done
  k=$(kids "$2")
  if [ -n "$k" ]; then
    for c in $k; do end "$1" "$c"; done
  elif [ "$n" -lt 200 ] || [ "$1" = KILL ]; then
    case " $sent " in *" $1$2 "*) ;; *) sent="$sent $1$2"; kill "-$1" "$2" ;; esac
  fi
  kill -CONT "$2"
}
(
  while read -r _ <&3; do :; done
  trap "" TERM
  sent= i=0
  while kill -0 "$p" && [ "$i" -lt 100 ]; do
    if [ "$i" -lt 25 ]; then end TERM "$p"; else end KILL "$p"; fi
    i=$((i + 1))
    sleep 0.2 || sleep 1
  done
) >/dev/null 2>&1 &
w=$!
exec 3<&-
wait "$p"
c=$?
{ kill "$w"; wait "$w"; } 2>/dev/null
exit "$c"`;

const CONTAINER = /^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,254}$/;
const ENV_NAME = /^[A-Za-z_][A-Za-z0-9_]*$/;

/** Whether s can name an environment variable. */
export const validEnvName = (s: string) => ENV_NAME.test(s);

/** Throws if a command cannot be run as given. Messages never repeat its arguments. */
export function checkCommand(c: Command): void {
  if (!Array.isArray(c.argv) || c.argv.length === 0 || c.argv.some((a) => typeof a !== "string")) throw new Error("a command is a list: the program, then its arguments");
  if (c.argv[0] === "" || c.argv[0]!.startsWith("-")) throw new Error("the command's first item must be a program");
  if (c.argv.some((a) => a.includes("\0")) || c.cwd?.includes("\0")) throw new Error("a command cannot contain a NUL character");
  if (c.container !== undefined && !CONTAINER.test(c.container)) throw new Error(`container ${JSON.stringify(c.container)}: not a container name or id`);
  for (const k of Object.keys(c.env ?? {})) if (!validEnvName(k)) throw new Error(`${JSON.stringify(k)} is not an environment variable name`);
}

/** The process that runs a command under the guard: what to start here, and the environment to add. */
export function guardedArgv(c: Command): { argv: string[]; env: Record<string, string> } {
  checkCommand(c);
  const env = c.env ?? {};
  const guard = ["-c", GUARD_SCRIPT, "ferrybox-guard", ...c.argv];
  if (c.container === undefined) return { argv: ["/bin/sh", ...guard], env };
  const flags = Object.keys(env).flatMap((k) => ["-e", k]);
  if (c.cwd !== undefined) flags.push("-w", c.cwd);
  return { argv: ["docker", "exec", "-i", ...flags, c.container, "sh", ...guard], env };
}

const SECRET_NAME = /PASS|PWD|SECRET|TOKEN|KEY|AUTH|CRED|URL|URI|DSN/i;
/** Names that match SECRET_NAME and hold plain paths. */
const NOT_SECRET = new Set(["PWD", "OLDPWD", "SSH_AUTH_SOCK"]);

/** The values that must not appear in an error: everything given to the command, and this process's own secrets. */
function secretValues(env: Record<string, string>): string[] {
  const vals = Object.values(env);
  for (const [k, v] of Object.entries(process.env)) if (v && SECRET_NAME.test(k) && !NOT_SECRET.has(k)) vals.push(v);
  return [...new Set(vals)].filter((v) => v.length >= 4).sort((a, b) => b.length - a.length);
}

/** Removes known secrets, logins in URLs, and `password=…` from text a command printed. */
export function scrub(text: string, secrets: string[] = []): string {
  for (const s of secrets) text = text.replaceAll(s, "***");
  return text
    .replace(/:\/\/\S*@/g, "://***@")
    .replace(/\b(pass(?:word|wd|phrase)?|pwd|secret|token)(["']?\s*[=:]\s*)(?!(?:YES|NO)\b)("[^"]*"|'[^']*'|[^\s,;)]+)/gi, "$1$2***");
}

const STDERR_KEEP = 16 * 1024;
const STDERR_SHOW = 1000;

/** Keeps the end of stderr, however much a command writes. */
class Tail {
  #parts: Buffer[] = [];
  #size = 0;
  #cut = false;

  push(b: Buffer): void {
    this.#parts.push(b);
    this.#size += b.length;
    if (this.#size > 2 * STDERR_KEEP) {
      const all = Buffer.concat(this.#parts);
      this.#parts = [Buffer.from(all.subarray(all.length - STDERR_KEEP))];
      this.#size = STDERR_KEEP;
      this.#cut = true;
    }
  }

  /** The end of the text without secrets. Secrets go before it is shortened, so none is cut in half and missed. */
  text(secrets: string[]): string {
    let s = Buffer.concat(this.#parts).toString("utf8");
    if (this.#cut) {
      const nl = s.indexOf("\n");
      s = s.slice(nl >= 0 ? nl + 1 : STDERR_KEEP / 2);
    }
    // eslint-disable-next-line no-control-regex
    s = scrub(s, secrets).replace(/[\x00-\x08\x0b-\x1f\x7f]/g, "").trim();
    return s.length > STDERR_SHOW ? "…" + s.slice(-STDERR_SHOW) : s;
  }
}

/** How long a stopped command gets before its local process is killed: more than the guard's own 5 s. */
const STOP_MS = 8000;

/**
 * Runs a command and yields its standard output. It ends normally only after
 * the command exited with status 0; otherwise it throws a CommandError. If
 * the reader stops early or signal aborts, the command is stopped first.
 */
export async function* commandOutput(c: Command, signal?: AbortSignal): AsyncGenerator<Uint8Array> {
  if (process.platform === "win32") throw new Error("command and database sources need a POSIX shell; Windows is not supported");
  const { argv, env } = guardedArgv(c);
  const where = c.container === undefined ? "" : ` in container ${c.container}`;
  const what = `${c.argv[0]!.slice(0, 200)}${where}`;
  const stopped = () => new CommandError(`${what} was stopped before it finished`, "COMMAND_STOPPED");
  if (signal?.aborted) throw stopped();

  const childEnv: NodeJS.ProcessEnv = { ...process.env, ...env };
  // The command has no use for this client's own token.
  if (!("FERRYBOX_TOKEN" in env)) delete childEnv.FERRYBOX_TOKEN;
  const secrets = secretValues(env);
  // Its own session: Ctrl-C reaches this client only, whose end then closes
  // the guard's input, instead of killing the guard and leaving the command.
  const child = spawn(argv[0]!, argv.slice(1), {
    stdio: ["pipe", "pipe", "pipe"],
    detached: true,
    env: childEnv,
    ...(c.container === undefined && c.cwd !== undefined ? { cwd: c.cwd } : {}),
  });

  let wake = () => {};
  let ended = false;
  let failure: Error | undefined;
  let status: { code: number | null; signal: NodeJS.Signals | null } | undefined;
  const event = () => wake();
  const until = async (done: () => boolean) => {
    while (!done()) await new Promise<void>((r) => (wake = r));
  };
  const stderr = new Tail();
  child.on("error", (e) => {
    failure ??= e;
    wake();
  });
  child.on("close", (code, sig) => {
    status = { code, signal: sig };
    wake();
  });
  child.stdin.on("error", () => {}); // it may exit first
  child.stderr.on("data", (b: Buffer) => stderr.push(b));
  child.stderr.on("error", () => {});
  child.stdout.on("readable", event);
  child.stdout.on("end", () => {
    ended = true;
    wake();
  });
  child.stdout.on("error", (e) => {
    failure ??= e;
    wake();
  });
  signal?.addEventListener("abort", event);

  try {
    for (;;) {
      if (signal?.aborted) throw stopped();
      if (failure) break;
      const b = child.stdout.read() as Buffer | null;
      if (b) yield b;
      else if (ended) break;
      else await new Promise<void>((r) => (wake = r));
    }
    // The output's end says nothing about success: wait for the exit status.
    await until(() => status !== undefined || failure !== undefined || signal?.aborted === true);
    if (signal?.aborted) throw stopped();
    if (failure) {
      const code = (failure as NodeJS.ErrnoException).code;
      if (code === "ENOENT" && c.container !== undefined) throw new CommandError("docker is not installed here, or not on PATH", "COMMAND_NOT_FOUND");
      if (code === "ENOENT" && c.cwd !== undefined) throw new CommandError(`cannot run ${what}: its folder ${c.cwd} does not exist`, "COMMAND_NOT_FOUND");
      throw new CommandError(`cannot run ${what}: ${scrub(code ?? failure.message, secrets)}`, "COMMAND_NOT_FOUND");
    }
    const { code, signal: sig } = status!;
    if (code === 0) return;
    const err = stderr.text(secrets);
    if (code === 127 && /^ferrybox: command not found$/m.test(err)) throw new CommandError(`${c.argv[0]} is not installed${where || " here"}, or not on PATH`, "COMMAND_NOT_FOUND", code, err);
    const how = sig ? `was ended by ${sig}` : code! > 128 && code! < 160 ? `was ended by signal ${code! - 128}` : `failed with exit status ${code}`;
    throw new CommandError(`${what} ${how}${err ? `: ${err}` : ""}`, "COMMAND_FAILED", code ?? undefined, err);
  } finally {
    signal?.removeEventListener("abort", event);
    if (status === undefined && child.pid !== undefined) {
      // Close the guard's input and keep reading, so that the exit seen here
      // means the command itself is gone, in a container too.
      child.stdout.off("readable", event);
      child.stdout.resume();
      child.stdin.destroy();
      const timer = setTimeout(() => {
        try {
          if (child.exitCode === null && child.signalCode === null) process.kill(-child.pid!, "SIGKILL");
        } catch {
          // it exited meanwhile
        }
        child.stdout.destroy();
        child.stderr.destroy();
      }, STOP_MS);
      await until(() => status !== undefined);
      clearTimeout(timer);
    } else if (child.pid !== undefined) {
      child.stdin.destroy();
    }
  }
}
