import { execFile } from "node:child_process";
import { promisify } from "node:util";

const execFileAsync = promisify(execFile);

export interface DejaSessionHit {
  harness: string;
  id: string;
  project: string;
  title?: string;
  started?: string;
  updated?: string;
  snippet?: string;
  strict?: boolean;
}

export interface SearchResultEnvelope {
  tier: string;
  strictHits: DejaSessionHit[];
  nearestHits: DejaSessionHit[];
}

export interface ShowSessionMessage {
  role: string;
  text: string;
  time?: string;
}

export interface ShowSessionEnvelope {
  harness: string;
  id: string;
  project: string;
  started?: string;
  updated?: string;
  messages: ShowSessionMessage[];
}

function normalizeHit(raw: unknown): DejaSessionHit {
  const item = (raw && typeof raw === "object" ? raw : {}) as Record<string, unknown>;
  const session =
    item.session && typeof item.session === "object" && !Array.isArray(item.session)
      ? (item.session as Record<string, unknown>)
      : item;
  const snippets = Array.isArray(item.snippets) ? item.snippets : undefined;
  const firstSnippet = snippets?.find((s): s is string => typeof s === "string" && s.length > 0);
  const fallbackSnippet =
    typeof item.snippet === "string"
      ? item.snippet
      : typeof session.snippet === "string"
        ? session.snippet
        : undefined;
  return {
    harness: String(session.harness || ""),
    id: String(session.id || ""),
    project: String(session.project || ""),
    title: typeof session.title === "string" && session.title ? session.title : undefined,
    started: typeof session.started === "string" && session.started ? session.started : undefined,
    updated: typeof session.updated === "string" && session.updated ? session.updated : undefined,
    snippet: firstSnippet ?? fallbackSnippet,
    strict: Boolean(item.strict ?? session.strict),
  };
}

export function parseSearchJSON(raw: string): SearchResultEnvelope {
  const parsed = JSON.parse(raw);
  if (Array.isArray(parsed)) {
    return {
      tier: "exact",
      strictHits: parsed.map(normalizeHit).filter((h) => h.id.length > 0),
      nearestHits: [],
    };
  }
  const tier = typeof parsed?.tier === "string" ? parsed.tier : "exact";
  const rawHits: unknown[] = Array.isArray(parsed?.hits) ? parsed.hits : [];
  const hits = rawHits.map(normalizeHit).filter((h) => h.id.length > 0);
  if (tier === "relevance") {
    const strictHits = hits.filter((h) => Boolean(h.strict));
    const nearestHits = hits.filter((h) => !h.strict);
    return { tier, strictHits, nearestHits };
  }
  return { tier, strictHits: hits, nearestHits: [] };
}

export function parseLastJSON(raw: string): DejaSessionHit[] {
  const parsed = JSON.parse(raw);
  const arr: unknown[] = Array.isArray(parsed)
    ? parsed
    : Array.isArray(parsed?.sessions)
      ? parsed.sessions
      : Array.isArray(parsed?.hits)
        ? parsed.hits
        : [];
  return arr.map(normalizeHit).filter((h) => h.id.length > 0);
}

export function parseShowJSON(raw: string): ShowSessionEnvelope {
  const parsed = JSON.parse(raw);
  const s = parsed?.session ?? parsed ?? {};
  return {
    harness: String(s.harness || ""),
    id: String(s.id || ""),
    project: String(s.project || ""),
    started: s.started ? String(s.started) : undefined,
    updated: s.updated ? String(s.updated) : undefined,
    messages: Array.isArray(s.messages) ? s.messages : [],
  };
}

function parsePosixCdCommand(command: string): string | undefined {
  const head = command.match(/^cd\s+/);
  if (!head) return undefined;

  let i = head[0].length;
  let cwd = "";
  while (i < command.length) {
    const ch = command[i];
    if (ch === "'") {
      const close = command.indexOf("'", i + 1);
      if (close < 0) return undefined;
      cwd += command.slice(i + 1, close);
      i = close + 1;
      continue;
    }
    if (ch === '"') {
      i++;
      let closed = false;
      while (i < command.length) {
        const inner = command[i];
        if (inner === "\\" && i + 1 < command.length && '"\\$`\n'.includes(command[i + 1])) {
          cwd += command[i + 1];
          i += 2;
          continue;
        }
        if (inner === '"') {
          i++;
          closed = true;
          break;
        }
        cwd += inner;
        i++;
      }
      if (!closed) return undefined;
      continue;
    }
    if (ch === "\\") {
      if (i + 1 >= command.length) return undefined;
      cwd += command[i + 1];
      i += 2;
      continue;
    }
    if (/\s/.test(ch) || command.startsWith("&&", i)) {
      break;
    }
    cwd += ch;
    i++;
  }

  const rest = command.slice(i);
  if (!/^\s*&&\s*\S/.test(rest)) return undefined;
  return cwd || undefined;
}

export function parseResumeOutput(raw: string): { command: string; cwd?: string } {
  const command = String(raw || "")
    .split(/\r?\n/)
    .map((l) => l.trim())
    .find((l) => l.length > 0 && !l.startsWith("deja:")) || "";
  const cwd = parsePosixCdCommand(command);
  return cwd ? { command, cwd } : { command };
}

export function quoteConversationMarkdown(session: ShowSessionEnvelope): string {
  const header = `# ${session.project || session.id} (${session.harness})\n\nSession ID: \`${session.id}\``;
  if (!session.messages.length) {
    return `${header}\n\n_No messages in window._`;
  }
  const blocks = session.messages.map((m) => {
    const quoted = String(m.text || "")
      .split(/\r?\n/)
      .map((line) => `> ${line}`)
      .join("\n");
    return `### ${m.role}${m.time ? ` · ${m.time}` : ""}\n\n${quoted}`;
  });
  return `${header}\n\n${blocks.join("\n\n---\n\n")}`;
}

export type DejaRunner = (bin: string, args: string[]) => Promise<string>;

export async function runDeja(bin: string, args: string[]): Promise<string> {
  const { stdout } = await execFileAsync(bin, args, { maxBuffer: 16 * 1024 * 1024, timeout: 15000, windowsHide: true });
  return String(stdout || "");
}

export function formatDejaError(err: unknown): string {
  if (err && typeof err === "object") {
    const maybe = err as { stderr?: unknown; message?: unknown };
    if (typeof maybe.stderr === "string" && maybe.stderr.trim()) {
      return maybe.stderr.trim();
    }
    if (typeof maybe.message === "string" && maybe.message.trim()) {
      return maybe.message.trim();
    }
  }
  return String(err);
}

export function formatSessionSelector(hit: Pick<DejaSessionHit, "harness" | "id">): string {
  const id = String(hit.id || "").trim();
  const harness = String(hit.harness || "").trim();
  if (!id) return "";
  if (harness && !id.startsWith(`${harness}:`)) {
    return `${harness}:${id}`;
  }
  return id;
}

export function buildResumeArgs(hit: Pick<DejaSessionHit, "harness" | "id">): string[] {
  const selector = formatSessionSelector(hit);
  if (!selector) {
    throw new Error("Session ID is required to resume");
  }
  return ["resume", selector];
}

export async function resolveResume(
  bin: string,
  hit: Pick<DejaSessionHit, "harness" | "id">,
  runner: DejaRunner = runDeja,
): Promise<{ command: string; cwd?: string }> {
  const out = await runner(bin, buildResumeArgs(hit));
  const parsed = parseResumeOutput(out);
  if (!parsed.command) {
    throw new Error(out.trim() || `No resume command for ${hit.id}`);
  }
  return parsed;
}

export async function loadSessions(
  bin: string,
  query: string,
  runner: DejaRunner = runDeja,
): Promise<SearchResultEnvelope> {
  const q = query.trim();
  if (q) {
    const out = await runner(bin, ["search", "--json", "--limit", "25", "--", q]);
    return parseSearchJSON(out);
  }
  const out = await runner(bin, ["last", "30", "--json"]);
  return { tier: "exact", strictHits: parseLastJSON(out), nearestHits: [] };
}

export async function loadRecentSessions(
  bin: string,
  limit = 100,
  runner: DejaRunner = runDeja,
): Promise<DejaSessionHit[]> {
  const out = await runner(bin, ["last", String(limit), "--json"]);
  return parseLastJSON(out);
}

export interface PbcopyChild {
  stdin: NodeJS.WritableStream | null;
}

export type PbcopySpawner = (
  file: string,
  args: string[],
  options: { timeout: number; windowsHide: boolean },
  callback: (error: Error | null, stdout: string, stderr: string) => void,
) => PbcopyChild;

export function copyWithPbcopy(
  text: string,
  spawner: PbcopySpawner = (file, args, options, callback) =>
    execFile(file, args, { ...options, windowsHide: true }, callback),
): Promise<void> {
  return new Promise((resolve, reject) => {
    let settled = false;
    const finish = (err?: Error) => {
      if (settled) return;
      settled = true;
      if (err) reject(err);
      else resolve();
    };

    let child: PbcopyChild;
    try {
      child = spawner("/usr/bin/pbcopy", [], { timeout: 10000, windowsHide: true }, (err, _stdout, stderr) => {
        if (err) {
          const detail = String(stderr || "").trim();
          finish(detail ? new Error(detail) : err);
          return;
        }
        finish();
      });
    } catch (err) {
      finish(err instanceof Error ? err : new Error(String(err)));
      return;
    }

    if (!child?.stdin) {
      finish(new Error("pbcopy stdin is unavailable"));
      return;
    }

    child.stdin.once("error", (err: Error) => {
      finish(err);
    });
    child.stdin.end(text);
  });
}

export type CommandRunner = (file: string, args: string[]) => Promise<unknown>;

const defaultCommandRunner: CommandRunner = (file, args) =>
  execFileAsync(file, args, { timeout: 10000, windowsHide: true });

export async function runInTerminalApp(cmd: string, runner: CommandRunner = defaultCommandRunner): Promise<void> {
  const script = `tell application "Terminal"\nactivate\ndo script ${JSON.stringify(cmd)}\nend tell`;
  await runner("/usr/bin/osascript", ["-e", script]);
}

export async function openProjectFolder(cwd: string, runner: CommandRunner = defaultCommandRunner): Promise<void> {
  await runner("/usr/bin/open", [cwd]);
}
