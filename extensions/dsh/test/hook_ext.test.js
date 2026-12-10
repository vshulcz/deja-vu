import assert from "node:assert/strict";
import { chmodSync, mkdtempSync, readFileSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { register } from "node:module";

let dshToolsRegistered = false;

const skip = process.platform === "win32";

function makeExtStub(mode) {
  const dir = mkdtempSync(join(tmpdir(), "deja-dsh-ext-"));
  const bin = join(dir, "deja");
  const calls = join(dir, "calls.log");
  writeFileSync(
    bin,
    `#!/usr/bin/env node
const fs = require("node:fs");
const args = process.argv.slice(2);
if (args[0] === "version") { console.log("deja 0.0.0-test"); process.exit(0); }
const needsStdin = args[0] === "hook-ext" || (args[0] && args[0].startsWith("hook-"));
let input = "";
if (needsStdin) {
  try { input = fs.readFileSync(0, "utf8"); } catch {}
}
fs.appendFileSync(${JSON.stringify(calls)}, JSON.stringify({ args, input, cwd: process.cwd() }) + "\\n");
if (args[0] === "hook-ext") {
  const op = args[args.indexOf("--op") + 1] || "";
  const req = input ? JSON.parse(input) : {};
  if (${JSON.stringify(mode)} === "deny") {
    process.stdout.write(JSON.stringify({ ok: false, kind: "error", error: "blocked by policy" }) + "\\n");
    process.exit(1);
  }
  if (${JSON.stringify(mode)} === "legacy") {
    process.stderr.write("unknown command hook-ext\\n");
    process.exit(2);
  }
  if (${JSON.stringify(mode)} === "transient-once") {
    if (op === "context" || op === "tool-before") {
      const marker = ${JSON.stringify(calls)} + ".transient-" + op;
      if (!fs.existsSync(marker)) {
        fs.writeFileSync(marker, "1");
        process.stderr.write("temporary failure\\n");
        process.exit(1);
      }
    }
  }
  if (op === "context") {
    process.stdout.write(JSON.stringify({ ok: true, kind: "hook", context: "EXT-CTX", note: "EXT-NOTE-CTX" }) + "\\n");
  } else if (op === "prompt") {
    process.stdout.write(JSON.stringify({ ok: true, kind: "hook", context: "EXT-PROMPT", note: "EXT-NOTE-PROMPT" }) + "\\n");
  } else if (op === "slash") {
    process.stdout.write(JSON.stringify({ ok: true, kind: "slash", output: "EXT-SLASH:" + (req.args || "") }) + "\\n");
  } else if (op === "tool-before") {
    process.stdout.write(JSON.stringify({ ok: true, kind: "hook", context: "EXT-TOOL-BEFORE" }) + "\\n");
  } else if (op === "tool-after") {
    process.stdout.write(JSON.stringify({ ok: true, kind: "hook", context: "EXT-TOOL-AFTER" }) + "\\n");
  } else {
    process.stdout.write(JSON.stringify({ ok: true, kind: "ok" }) + "\\n");
  }
  process.exit(0);
}
if (args[0] === "hook-context") {
  process.stdout.write(JSON.stringify({ systemMessage: "LEGACY-NOTE-CTX", hookSpecificOutput: { additionalContext: "LEGACY-CTX" } }) + "\\n");
  process.exit(0);
}
if (args[0] === "hook-prompt") {
  process.stdout.write(JSON.stringify({ systemMessage: "LEGACY-NOTE-PROMPT", hookSpecificOutput: { additionalContext: "LEGACY-PROMPT" } }) + "\\n");
  process.exit(0);
}
if (args[0] === "hook-tool") {
  process.stdout.write("LEGACY-TOOL-BEFORE\\n");
  process.exit(0);
}
if (args[0] === "hook-tool-after") {
  process.stdout.write("LEGACY-TOOL-AFTER\\n");
  process.exit(0);
}
if (args[0] === "search") {
  process.stdout.write("LEGACY-SLASH\\n");
  process.exit(0);
}
process.exit(0);
`,
  );
  chmodSync(bin, 0o755);
  const logged = () => {
    try {
      return readFileSync(calls, "utf8")
        .split("\n")
        .filter(Boolean)
        .map((line) => JSON.parse(line));
    } catch {
      return [];
    }
  };
  return { dir, bin, logged, cleanup: () => rmSync(dir, { recursive: true, force: true }) };
}

function makeHost(cwd) {
  const seen = { contexts: new Map(), tools: new Map(), route: null, command: null, handlers: new Map() };
  const all = {
    connection: { fetch: { register: (r) => (seen.route = r) } },
    webServer: {},
    sessions: { flush: async () => {} },
    on(ev, fn) {
      if (!seen.handlers.has(ev)) seen.handlers.set(ev, []);
      seen.handlers.get(ev).push(fn);
    },
  };
  seen.ctx = {
    tools: { register: (t) => seen.tools.set(t.name, t) },
    commands: { register: (c) => (seen.command = c) },
    systemPrompt: { context: (c) => seen.contexts.set(c.name, c.text) },
    inject(deps, cb) {
      if (deps.every((d) => Object.hasOwn(all, d))) {
        const injected = Object.fromEntries(deps.map((d) => [d, all[d]]));
        if (deps.includes("sessions")) injected.on = all.on;
        cb(injected);
      }
    },
    on: all.on,
  };
  seen.assembly = (sid, prompt) => {
    const log = [
      { type: "user/message", data: { role: "user", source: { kind: "user" }, content: [{ type: "text", text: prompt }] } },
    ];
    return {
      agent: {
        sessionId: sid,
        session: { header: { cwd }, get seq() { return log.length; }, eventAt: (i) => log[i] },
      },
    };
  };
  seen.flush = async (ev, ...args) => {
    for (const fn of seen.handlers.get(ev) || []) {
      await fn(...args);
    }
  };
  seen.postExecute = async (exec, result) => {
    let out = { kind: "accept" };
    for (const fn of seen.handlers.get("tools/post-execute") || []) {
      out = await fn(exec, result, async () => out);
    }
    return out;
  };
  return seen;
}

async function withDSHEnv(stub, tag, fn) {
  const prevBin = process.env.DEJA_BIN;
  const prevHome = process.env.DSH_HOME;
  process.env.DEJA_BIN = stub.bin;
  process.env.DSH_HOME = stub.dir;
  try {
    const { default: apply } = await import(`../index.js?${tag}`);
    const h = makeHost(stub.dir);
    apply(h.ctx, {});
    await fn(h);
  } finally {
    if (prevBin === undefined) delete process.env.DEJA_BIN;
    else process.env.DEJA_BIN = prevBin;
    if (prevHome === undefined) delete process.env.DSH_HOME;
    else process.env.DSH_HOME = prevHome;
  }
}

test("routes dsh contexts, command, compaction, tools, and session end through hook-ext", { skip }, async () => {
  const stub = makeExtStub("ok");
  try {
    await withDSHEnv(stub, "ext-ok", async (h) => {
      assert.equal(h.contexts.get("deja:project")(h.assembly("session-s1", "why")), "EXT-CTX");
      assert.equal(h.contexts.get("deja:recall")(h.assembly("session-s1", "why")), "EXT-PROMPT");

      const notesRes = await h.route.fetch(new Request("http://127.0.0.1/api/deja-notes?session=session-s1"));
      assert.deepEqual((await notesRes.json()).notes, ["EXT-NOTE-CTX", "EXT-NOTE-PROMPT"]);

      const slashRes = await h.command.handler({ rawInput: "staging queue", agent: { sessionId: "session-s1" } });
      assert.equal(slashRes.kind, "success");
      assert.match(slashRes.text, /EXT-SLASH:staging queue/);

      const readRes = await h.postExecute({ name: "read", arguments: { file_path: "a.go" }, agent: { sessionId: "session-s1", session: { header: { cwd: stub.dir } } } }, {});
      assert.equal(readRes.additionalContexts.length, 1);
      assert.equal(readRes.additionalContexts[0].content[0].text, "EXT-TOOL-BEFORE");

      const bashFail = await h.postExecute(
        { name: "bash", arguments: { command: "go test ./..." }, agent: { sessionId: "session-s1", session: { header: { cwd: stub.dir } } } },
        { isError: false, content: [{ type: "text", text: "FAIL pkg\n[exit code: 1]" }] },
      );
      assert.equal(bashFail.additionalContexts.length, 1);
      assert.equal(bashFail.additionalContexts[0].content[0].text, "EXT-TOOL-AFTER");

      const bashOk = await h.postExecute(
        { name: "bash", arguments: { command: "true" }, agent: { sessionId: "session-s1", session: { header: { cwd: stub.dir } } } },
        { isError: false, content: [{ type: "text", text: "ok\n[exit code: 0]" }] },
      );
      assert.equal(bashOk.additionalContexts, undefined);

      await h.flush("session/event", { id: "session-s1", header: { cwd: stub.dir } }, { type: "compaction/start" });
      await h.flush("session/created", { id: "session-s1", header: { cwd: stub.dir } });
      await h.flush("session/disposed", { id: "session-s1", header: { cwd: stub.dir } });
    });

    for (
      let i = 0;
      i < 80 &&
      !(stub.logged().some((e) => e.args.includes("precompact")) &&
        stub.logged().some((e) => e.args.includes("session-end")));
      i++
    ) {
      await new Promise((r) => setTimeout(r, 25));
    }
    const entries = stub.logged();
    assert.ok(entries.length >= 8, JSON.stringify(entries));
    assert.ok(entries.every((e) => e.args[0] === "hook-ext"), JSON.stringify(entries));
    const afterCall = entries.find((e) => e.args.includes("tool-after"));
    assert.ok(afterCall, "expected tool-after call for bash [exit code: 1]");
    const afterReq = JSON.parse(afterCall.input);
    assert.equal(afterReq.is_error, true);
    assert.equal(afterReq.tool_response, "FAIL pkg");
  } finally {
    stub.cleanup();
  }
});

test("falls back to legacy subcommands when hook-ext returns exit 2 non-JSON", { skip }, async () => {
  const stub = makeExtStub("legacy");
  try {
    await withDSHEnv(stub, "ext-legacy", async (h) => {
      assert.equal(h.contexts.get("deja:project")(h.assembly("session-s2", "why")), "LEGACY-CTX");
      assert.equal(h.contexts.get("deja:recall")(h.assembly("session-s2", "why")), "LEGACY-PROMPT");
      const slashRes = await h.command.handler({ rawInput: "staging", agent: { sessionId: "session-s2" } });
      assert.equal(slashRes.kind, "success");
      assert.match(slashRes.text, /LEGACY-SLASH/);

      const readRes = await h.postExecute({ name: "read", arguments: { file_path: "b.go" }, agent: { sessionId: "session-s2", session: { header: { cwd: stub.dir } } } }, {});
      assert.equal(readRes.additionalContexts[0].content[0].text, "LEGACY-TOOL-BEFORE");

      const bashFail = await h.postExecute(
        { name: "bash", arguments: { command: "make" }, agent: { sessionId: "session-s2", session: { header: { cwd: stub.dir } } } },
        { isError: false, content: [{ type: "text", text: "boom\n[exit code: 1]" }] },
      );
      assert.equal(bashFail.additionalContexts[0].content[0].text, "LEGACY-TOOL-AFTER");

      await h.flush("session/event", { id: "session-s2", header: { cwd: stub.dir } }, { type: "compaction/start" });
      await h.flush("session/created", { id: "session-s2", header: { cwd: stub.dir } });
      await h.flush("session/disposed", { id: "session-s2", header: { cwd: stub.dir } });
    });

    for (
      let i = 0;
      i < 80 &&
      !(stub.logged().some((e) => e.args[0] === "hook-precompact") &&
        stub.logged().some((e) => e.args[0] === "hook-session-end"));
      i++
    ) {
      await new Promise((r) => setTimeout(r, 25));
    }
    const entries = stub.logged();
    assert.equal(entries.filter((e) => e.args[0] === "hook-ext").length, 1, "should cache hookExt=false after non-JSON exit 2");
    assert.ok(entries.some((e) => e.args[0] === "hook-context"));
    assert.ok(entries.some((e) => e.args[0] === "hook-prompt"));
    assert.ok(entries.some((e) => e.args[0] === "search"));
    assert.ok(entries.some((e) => e.args[0] === "hook-tool"));
    assert.ok(entries.some((e) => e.args[0] === "hook-tool-after"));
    assert.ok(entries.some((e) => e.args[0] === "hook-precompact"));
    assert.ok(entries.some((e) => e.args[0] === "hook-session-end"));
  } finally {
    stub.cleanup();
  }
});

test("does not fall back when hook-ext returns ok:false JSON envelope on exit 1", { skip }, async () => {
  const stub = makeExtStub("deny");
  try {
    await withDSHEnv(stub, "ext-deny", async (h) => {
      assert.equal(h.contexts.get("deja:project")(h.assembly("session-s3", "why")), "");
      assert.equal(h.contexts.get("deja:recall")(h.assembly("session-s3", "why")), "");
      const slashRes = await h.command.handler({ rawInput: "staging", agent: { sessionId: "session-s3" } });
      assert.equal(slashRes.kind, "error");
      assert.equal(slashRes.text, "blocked by policy");

      const readRes = await h.postExecute({ name: "read", arguments: { file_path: "c.go" }, agent: { sessionId: "session-s3", session: { header: { cwd: stub.dir } } } }, {});
      assert.equal(readRes.additionalContexts, undefined);

      const bashFail = await h.postExecute(
        { name: "bash", arguments: { command: "make" }, agent: { sessionId: "session-s3", session: { header: { cwd: stub.dir } } } },
        { isError: false, content: [{ type: "text", text: "boom\n[exit code: 1]" }] },
      );
      assert.equal(bashFail.additionalContexts, undefined);

      await h.flush("session/event", { id: "session-s3", header: { cwd: stub.dir } }, { type: "compaction/start" });
      await h.flush("session/created", { id: "session-s3", header: { cwd: stub.dir } });
      await h.flush("session/disposed", { id: "session-s3", header: { cwd: stub.dir } });
    });

    for (
      let i = 0;
      i < 80 &&
      !(stub.logged().some((e) => e.args.includes("precompact")) &&
        stub.logged().some((e) => e.args.includes("session-end")));
      i++
    ) {
      await new Promise((r) => setTimeout(r, 25));
    }
    const entries = stub.logged();
    assert.ok(entries.length >= 6, JSON.stringify(entries));
    assert.ok(entries.every((e) => e.args[0] === "hook-ext"), "expected zero legacy fallbacks on ok:false");
  } finally {
    stub.cleanup();
  }
});

test("transient hook-ext exit 1 falls back once without disabling future hook-ext calls", { skip }, async () => {
  const stub = makeExtStub("transient-once");
  try {
    await withDSHEnv(stub, "ext-transient", async (h) => {
      const firstCtx = h.contexts.get("deja:project")(h.assembly("session-t1", "why"));
      assert.match(firstCtx, /LEGACY-CTX/);
      const nextPrompt = h.contexts.get("deja:recall")(h.assembly("session-t1", "why"));
      assert.match(nextPrompt, /EXT-PROMPT/);

      const firstTool = await h.postExecute({ name: "read", arguments: { file_path: "a.go" }, agent: { sessionId: "session-t1", session: { header: { cwd: stub.dir } } } }, {});
      assert.equal(firstTool.additionalContexts[0].content[0].text, "LEGACY-TOOL-BEFORE");
      const nextTool = await h.postExecute({ name: "read", arguments: { file_path: "b.go" }, agent: { sessionId: "session-t1", session: { header: { cwd: stub.dir } } } }, {});
      assert.equal(nextTool.additionalContexts[0].content[0].text, "EXT-TOOL-BEFORE");
    });

    const extOps = stub.logged().filter((e) => e.args[0] === "hook-ext").map((e) => e.args[e.args.indexOf("--op") + 1]);
    assert.ok(extOps.includes("context"));
    assert.ok(extOps.includes("prompt"));
    assert.equal(extOps.filter((op) => op === "tool-before").length, 2);
  } finally {
    stub.cleanup();
  }
});

test("passes session workspace cwd from all agent tools through hook-ext and legacy fallback", { skip }, async () => {
  if (!dshToolsRegistered) {
    register(
      "data:text/javascript," +
        encodeURIComponent(
          'export async function resolve(specifier, ctx, next) { if (specifier === "@deepseek-ai/dsh-tools") return { shortCircuit: true, url: "data:text/javascript,export const defineTool = (d) => d;" }; return next(specifier, ctx); }',
        ),
    );
    dshToolsRegistered = true;
  }
  const workspace = realpathSync(mkdtempSync(join(tmpdir(), "deja-dsh-ws-")));
  const stubOk = makeExtStub("ok");
  const stubLegacy = makeExtStub("legacy");
  const exec = { agent: { session: { header: { cwd: workspace } } } };
  const calls = [
    ["deja_recall", { query: "retry budget" }],
    ["deja_session", { query: "retry budget" }],
    ["deja_blame", { path: "cmd/deja/main.go" }],
    ["deja_fix", { error: "exit status 1" }],
    ["deja_how", { what: "go test" }],
    ["deja_remember", { text: "use plain go test locally" }],
  ];
  try {
    await withDSHEnv(stubOk, "ext-tools-cwd-ok", async (h) => {
      for (const [name, args] of calls) {
        const tool = h.tools.get(name);
        assert.ok(tool, `expected tool ${name} to be registered`);
        await tool.execute(args, exec);
      }
    });
    const okEntries = stubOk.logged();
    assert.equal(okEntries.length, calls.length, JSON.stringify(okEntries));
    for (let i = 0; i < calls.length; i++) {
      const entry = okEntries[i];
      const [name] = calls[i];
      const payload = JSON.parse(entry.input);
      assert.equal(entry.args[0], "hook-ext", `${name}: expected hook-ext`);
      assert.equal(entry.cwd, workspace, `${name}: hook-ext child cwd mismatch`);
      assert.equal(payload.cwd, workspace, `${name}: hook-ext payload cwd mismatch`);
      if (name === "deja_blame") {
        assert.equal(payload.mode, undefined, "deja_blame must not request raw json mode");
      }
    }

    await withDSHEnv(stubLegacy, "ext-tools-cwd-legacy", async (h) => {
      for (const [name, args] of calls) {
        const tool = h.tools.get(name);
        assert.ok(tool, `expected tool ${name} to be registered`);
        await tool.execute(args, exec);
      }
    });
    const legacyEntries = stubLegacy.logged();
    const probed = legacyEntries.filter((e) => e.args[0] === "hook-ext");
    assert.equal(probed.length, 1, JSON.stringify(legacyEntries));
    assert.equal(probed[0].cwd, workspace);
    const legacy = legacyEntries.filter((e) => e.args[0] !== "hook-ext");
    assert.equal(legacy.length, calls.length, JSON.stringify(legacyEntries));
    for (let i = 0; i < calls.length; i++) {
      const [name] = calls[i];
      assert.equal(legacy[i].cwd, workspace, `${name}: legacy child cwd mismatch`);
      if (name === "deja_blame") {
        assert.ok(!legacy[i].args.includes("--json"), `legacy deja_blame must not pass --json: ${JSON.stringify(legacy[i].args)}`);
      }
    }
  } finally {
    stubOk.cleanup();
    stubLegacy.cleanup();
    rmSync(workspace, { recursive: true, force: true });
  }
});

test("passes session workspace cwd from /deja slash command through hook-ext and legacy fallback", { skip }, async () => {
  const workspace = realpathSync(mkdtempSync(join(tmpdir(), "deja-dsh-slash-ws-")));
  const stubOk = makeExtStub("ok");
  const stubLegacy = makeExtStub("legacy");
  const invocation = { rawInput: "retry budget", agent: { sessionId: "s-slash", session: { header: { cwd: workspace } } } };
  try {
    await withDSHEnv(stubOk, "ext-slash-cwd-ok", async (h) => {
      const res = await h.command.handler(invocation);
      assert.equal(res.kind, "success");
    });
    const okEntries = stubOk.logged();
    assert.equal(okEntries.length, 2, JSON.stringify(okEntries));
    for (const entry of okEntries) {
      assert.equal(entry.args[0], "hook-ext");
      assert.equal(entry.cwd, workspace);
      assert.equal(JSON.parse(entry.input).cwd, workspace);
    }

    await withDSHEnv(stubLegacy, "ext-slash-cwd-legacy", async (h) => {
      const res = await h.command.handler(invocation);
      assert.equal(res.kind, "success");
    });
    const legacyEntries = stubLegacy.logged();
    const slashCall = legacyEntries.find((e) => e.args[0] === "search");
    const notesCall = legacyEntries.find((e) => e.args[0] === "hook-context" && e.args.includes("--notes"));
    assert.ok(slashCall, JSON.stringify(legacyEntries));
    assert.ok(notesCall, JSON.stringify(legacyEntries));
    assert.equal(slashCall.cwd, workspace);
    assert.equal(notesCall.cwd, workspace);
  } finally {
    stubOk.cleanup();
    stubLegacy.cleanup();
    rmSync(workspace, { recursive: true, force: true });
  }
});
