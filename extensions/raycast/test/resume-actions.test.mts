import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { EventEmitter } from "node:events";
import { Writable } from "node:stream";
import test from "node:test";
import { fileURLToPath } from "node:url";
import {
  buildResumeArgs,
  copyWithPbcopy,
  formatDejaError,
  formatSessionSelector,
  loadRecentSessions,
  loadSessions,
  openProjectFolder,
  parseResumeOutput,
  resolveResume,
  runInTerminalApp,
  type PbcopySpawner,
} from "../src/lib/deja.ts";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const srcDir = path.resolve(__dirname, "../src");

test("formatSessionSelector and buildResumeArgs qualify harness without --harness flag", () => {
  assert.equal(formatSessionSelector({ harness: "claude", id: "abc-123" }), "claude:abc-123");
  assert.deepEqual(buildResumeArgs({ harness: "claude", id: "abc-123" }), ["resume", "claude:abc-123"]);

  assert.equal(formatSessionSelector({ harness: "", id: "abc-123" }), "abc-123");
  assert.deepEqual(buildResumeArgs({ harness: "", id: "abc-123" }), ["resume", "abc-123"]);

  assert.equal(formatSessionSelector({ harness: "claude", id: "claude:abc-123" }), "claude:abc-123");
  assert.equal(formatSessionSelector({ harness: "openclaw", id: "agent:main:work" }), "openclaw:agent:main:work");

  assert.throws(() => buildResumeArgs({ harness: "claude", id: "   " }), /Session ID is required/);
});

test("resolveResume passes <harness>:<id> selector and surfaces errors", async () => {
  const calls: Array<{ bin: string; args: string[] }> = [];
  const res = await resolveResume(
    "/opt/homebrew/bin/deja",
    { harness: "codex", id: "019f-abc" },
    async (bin, args) => {
      calls.push({ bin, args });
      return "deja: restored session\ncd '/tmp/work' && codex resume 019f-abc\n";
    },
  );
  assert.deepEqual(calls, [{ bin: "/opt/homebrew/bin/deja", args: ["resume", "codex:019f-abc"] }]);
  assert.equal(res.command, "cd '/tmp/work' && codex resume 019f-abc");
  assert.equal(res.cwd, "/tmp/work");

  await assert.rejects(
    () =>
      resolveResume("/opt/homebrew/bin/deja", { harness: "claude", id: "missing" }, async () => {
        const err = new Error("Command failed") as Error & { stderr?: string };
        err.stderr = 'deja: no session matches "claude:missing"';
        throw err;
      }),
    (err: unknown) => formatDejaError(err).includes('no session matches "claude:missing"'),
  );

  await assert.rejects(
    () => resolveResume("/opt/homebrew/bin/deja", { harness: "claude", id: "s1" }, async () => "deja: cannot resume\n"),
    /deja: cannot resume/,
  );
});

test("parseResumeOutput unquotes POSIX shellQuote apostrophes, escapes, and complex paths", () => {
  const shellQuotedApostrophe = parseResumeOutput("cd '/tmp/bob'\"'\"'s dir' && claude --resume 019f\n");
  assert.equal(shellQuotedApostrophe.cwd, "/tmp/bob's dir");

  const doubleApostrophe = parseResumeOutput("cd '/tmp/a'\"'\"''\"'\"'b' && claude --resume 019f\n");
  assert.equal(doubleApostrophe.cwd, "/tmp/a''b");

  const backslashEscapedSingle = parseResumeOutput("cd '/tmp/bob'\\''s dir' && claude --resume 019f\n");
  assert.equal(backslashEscapedSingle.cwd, "/tmp/bob's dir");

  const trailingQuote = parseResumeOutput("cd '/tmp/a'\\''b'\\''' && codex resume 1\n");
  assert.equal(trailingQuote.cwd, "/tmp/a'b'");

  const doubleQuotesInsideSingle = parseResumeOutput("cd '/tmp/say \"hi\"' && claude --resume 1\n");
  assert.equal(doubleQuotesInsideSingle.cwd, '/tmp/say "hi"');

  const andAndInsideQuotes = parseResumeOutput("cd '/tmp/a && b' && claude --resume 1\n");
  assert.equal(andAndInsideQuotes.cwd, "/tmp/a && b");

  const doubleQuotedEscapes = parseResumeOutput('cd "/tmp/a \\"b\\" \\\\ c" && claude --resume 1\n');
  assert.equal(doubleQuotedEscapes.cwd, '/tmp/a "b" \\ c');

  const unquotedEscaped = parseResumeOutput("cd /tmp/my\\ dir/bob\\'s && claude --resume 1\n");
  assert.equal(unquotedEscaped.cwd, "/tmp/my dir/bob's");

  const plainUnquoted = parseResumeOutput("cd /tmp/plain && claude --resume 1\n");
  assert.equal(plainUnquoted.cwd, "/tmp/plain");

  const unclosed = parseResumeOutput("cd '/tmp/unclosed && claude --resume 1\n");
  assert.equal(unclosed.cwd, undefined);
});

test("copyWithPbcopy awaits completion and rejects on spawn, stdin, or exit errors", async () => {
  let written = "";
  let invokedFile = "";
  const okSpawner: PbcopySpawner = (file, _args, _opts, cb) => {
    invokedFile = file;
    const stdin = new Writable({
      write(chunk, _enc, next) {
        written += String(chunk);
        next();
      },
    });
    stdin.on("finish", () => cb(null, "", ""));
    return { stdin };
  };
  await copyWithPbcopy("cd '/tmp/app' && claude --resume 1", okSpawner);
  assert.equal(invokedFile, "/usr/bin/pbcopy");
  assert.equal(written, "cd '/tmp/app' && claude --resume 1");

  const nonZeroSpawner: PbcopySpawner = (_file, _args, _opts, cb) => {
    const stdin = new Writable({
      write(_chunk, _enc, next) {
        next();
      },
    });
    stdin.on("finish", () => cb(new Error("exit 1"), "", "pbcopy: pasteboard unavailable\n"));
    return { stdin };
  };
  await assert.rejects(() => copyWithPbcopy("cmd", nonZeroSpawner), /pbcopy: pasteboard unavailable/);

  const throwSpawner: PbcopySpawner = () => {
    throw new Error("spawn ENOENT");
  };
  await assert.rejects(() => copyWithPbcopy("cmd", throwSpawner), /spawn ENOENT/);

  const nullStdinSpawner: PbcopySpawner = () => ({ stdin: null });
  await assert.rejects(() => copyWithPbcopy("cmd", nullStdinSpawner), /stdin is unavailable/);

  const stdinErrorSpawner: PbcopySpawner = () => {
    class FakeWritable extends EventEmitter {
      end() {
        this.emit("error", new Error("EPIPE"));
        return this;
      }
    }
    return { stdin: new FakeWritable() as unknown as NodeJS.WritableStream };
  };
  await assert.rejects(() => copyWithPbcopy("cmd", stdinErrorSpawner), /EPIPE/);
});

test("runInTerminalApp and openProjectFolder await command runners and propagate errors", async () => {
  const ran: Array<{ file: string; args: string[] }> = [];
  await runInTerminalApp("claude --resume 1", async (file, args) => {
    ran.push({ file, args });
  });
  assert.equal(ran[0].file, "/usr/bin/osascript");
  assert.equal(ran[0].args[0], "-e");
  assert.ok(ran[0].args[1].includes(JSON.stringify("claude --resume 1")));

  await assert.rejects(
    () =>
      runInTerminalApp("claude --resume 1", async () => {
        throw new Error("osascript failed");
      }),
    /osascript failed/,
  );

  await openProjectFolder("/tmp/proj", async (file, args) => {
    ran.push({ file, args });
  });
  assert.deepEqual(ran[1], { file: "/usr/bin/open", args: ["/tmp/proj"] });

  await assert.rejects(
    () =>
      openProjectFolder("/tmp/proj", async () => {
        throw new Error("open failed");
      }),
    /open failed/,
  );
});

test("loadSessions, loadRecentSessions, and formatDejaError surface CLI failures", async () => {
  const calls: string[][] = [];
  const searchEnv = await loadSessions("/usr/local/bin/deja", "  auth bug ", async (_bin, args) => {
    calls.push(args);
    return JSON.stringify({
      tier: "exact",
      hits: [{ session: { harness: "claude", id: "s1", project: "/repo" } }],
    });
  });
  assert.deepEqual(calls[0], ["search", "--json", "--limit", "25", "--", "auth bug"]);
  assert.equal(searchEnv.strictHits.length, 1);

  const recentEnv = await loadSessions("/usr/local/bin/deja", "   ", async (_bin, args) => {
    calls.push(args);
    return JSON.stringify([{ harness: "codex", id: "s2", project: "/repo" }]);
  });
  assert.deepEqual(calls[1], ["last", "30", "--json"]);
  assert.equal(recentEnv.strictHits[0].id, "s2");

  await assert.rejects(
    () =>
      loadSessions("/usr/local/bin/deja", "boom", async () => {
        const err = new Error("Command failed") as Error & { stderr?: string };
        err.stderr = "deja: database locked";
        throw err;
      }),
    (err: unknown) => formatDejaError(err) === "deja: database locked",
  );

  await assert.rejects(
    () =>
      loadRecentSessions("/usr/local/bin/deja", 100, async () => {
        throw new Error("deja exited 2");
      }),
    /deja exited 2/,
  );
});

test("Raycast command components avoid swallowed catches and --harness resume flags", () => {
  const dejaSrc = fs.readFileSync(path.join(srcDir, "lib/deja.ts"), "utf8");
  const searchSrc = fs.readFileSync(path.join(srcDir, "search-sessions.tsx"), "utf8");
  const recentSrc = fs.readFileSync(path.join(srcDir, "recent-sessions.tsx"), "utf8");

  assert.equal(dejaSrc.includes("--harness"), false);
  assert.equal(searchSrc.includes(".catch(() => {})"), false);
  assert.equal(recentSrc.includes(".catch(() => {})"), false);

  const actionsIdx = searchSrc.indexOf("export function SessionActions");
  assert.ok(actionsIdx >= 0);
  assert.equal(searchSrc.slice(actionsIdx).includes("--harness"), false);

  assert.ok(searchSrc.includes("resolveResume(bin, hit)"));
  assert.ok(searchSrc.includes("await copyWithPbcopy(command)"));
  assert.ok(searchSrc.includes("showToast"));
  assert.ok(recentSrc.includes("showToast"));
});
