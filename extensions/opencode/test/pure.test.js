import { test } from "node:test"
import assert from "node:assert/strict"

import { chmodSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { delimiter, join } from "node:path"

import {
  argv,
  clampLimit,
  cliPluginPath,
  contextText,
  contributions,
  mcpWired,
  recallArgv,
  recallSilence,
  resolveDeja,
  stripJSONComments,
  userTurns,
  wellKnown,
} from "../lib.js"
import { DejaPlugin } from "../index.js"

test("contextText reads the hook shape deja prints", () => {
  const raw = JSON.stringify({
    systemMessage: "deja: recalled 3 prior sessions",
    hookSpecificOutput: { additionalContext: "past work" },
  })
  assert.deepEqual(contextText(raw), { context: "past work", receipt: "deja: recalled 3 prior sessions" })
})

test("contextText falls back to bare text", () => {
  assert.deepEqual(contextText("  past work  "), { context: "past work", receipt: "" })
  assert.deepEqual(contextText(""), { context: "", receipt: "" })
})

test("userTurns joins each user message's text, oldest first, skipping the assistant's", () => {
  const messages = [
    { info: { role: "user" }, parts: [{ type: "text", text: "old" }] },
    { info: { role: "assistant" }, parts: [{ type: "text", text: "reply" }] },
    { info: { role: "user" }, parts: [{ type: "text", text: "why" }, { type: "text", text: "this" }] },
  ]
  const turns = userTurns(messages)
  assert.deepEqual(turns.map((u) => u.prompt), ["old", "why\nthis"])
  assert.equal(turns[1].parts.length, 2)
  assert.deepEqual(userTurns(undefined), [])
})

test("clampLimit keeps the window small", () => {
  assert.equal(clampLimit(undefined), 5)
  assert.equal(clampLimit("3"), 3)
  assert.equal(clampLimit(0), 1)
  assert.equal(clampLimit(500), 20)
  assert.equal(clampLimit(NaN), 5)
})

// The plugin reads the installer's own config home, so the tests point it at a
// temporary one rather than at the machine's.
async function withConfigHome(dir, run) {
  const previous = process.env.XDG_CONFIG_HOME
  process.env.XDG_CONFIG_HOME = dir
  try {
    await run()
  } finally {
    if (previous === undefined) delete process.env.XDG_CONFIG_HOME
    else process.env.XDG_CONFIG_HOME = previous
    rmSync(dir, { recursive: true, force: true })
  }
}

const quietClient = () => ({ tui: { showToast: async () => {} } })

test("cliPluginPath follows the installer's own config home", () => {
  assert.equal(
    cliPluginPath({ XDG_CONFIG_HOME: "/cfg" }, "/home/x"),
    join("/cfg", "opencode", "plugins", "deja.js"),
  )
  assert.equal(
    cliPluginPath({}, "/home/x"),
    join("/home/x", ".config", "opencode", "plugins", "deja.js"),
  )
})

// opencode resolves both installs into one plugin list — verified with
// `opencode debug config` against a config home holding both — and each pushed
// the same recall onto the system prompt and raised the same toast.
test("the plugin stands down when the installer's own plugin is on disk", async () => {
  const dir = mkdtempSync(join(tmpdir(), "deja-oc-"))
  mkdirSync(join(dir, "opencode", "plugins"), { recursive: true })
  writeFileSync(join(dir, "opencode", "plugins", "deja.js"), "// installed by deja\n")
  await withConfigHome(dir, async () => {
    const hooks = await DejaPlugin({ client: quietClient(), directory: dir })
    assert.equal(hooks["experimental.chat.system.transform"], undefined)
    assert.equal(hooks["experimental.chat.messages.transform"], undefined)
  })
})

test("without it the recall hooks are installed", async () => {
  const dir = mkdtempSync(join(tmpdir(), "deja-oc-"))
  await withConfigHome(dir, async () => {
    const hooks = await DejaPlugin({ client: quietClient(), directory: dir })
    assert.equal(typeof hooks["experimental.chat.system.transform"], "function")
    assert.equal(typeof hooks["experimental.chat.messages.transform"], "function")
  })
})

// The package lagged the plugin `deja install` writes by two whole channels: a
// spawned agent got no memory, and a failed command never surfaced the repair.
test("every channel the generated plugin has, the package has", async () => {
  const dir = mkdtempSync(join(tmpdir(), "deja-oc-"))
  await withConfigHome(dir, async () => {
    const hooks = await DejaPlugin({ client: quietClient(), directory: dir })
    for (const name of [
      "experimental.chat.system.transform",
      "experimental.chat.messages.transform",
      "experimental.session.compacting",
      "tool.execute.before",
      "tool.execute.after",
    ]) {
      assert.equal(typeof hooks[name], "function", `${name} is not wired`)
    }
  })
})

test("the spawn hook rewrites a subagent's prompt, and only a subagent's", () => {
  const source = readFileSync(new URL("../index.js", import.meta.url), "utf8")
  const at = source.indexOf('"tool.execute.before"')
  const body = source.slice(at, source.indexOf('"tool.execute.after"'))
  assert.ok(body.includes('input?.tool !== "task"'), "not scoped to the spawn tool")
  assert.ok(body.includes("hook-tool"), "does not call the pre-tool hook")
  assert.ok(body.includes("updatedInput?.prompt"), "does not read the rewritten prompt")
  assert.ok(body.includes("args.prompt = next"), "does not put the recall in the child's prompt")
})

test("the after-tool hook folds the fix line into a failed command's output", () => {
  const source = readFileSync(new URL("../index.js", import.meta.url), "utf8")
  const at = source.indexOf('"tool.execute.after"')
  const body = source.slice(at)
  assert.ok(body.includes('input?.tool !== "bash"'), "not scoped to bash")
  assert.ok(body.includes("hook-tool-after"), "does not call the failure hook")
  assert.ok(body.includes("tool_response: { output: text }"), "does not pass the command output")
  assert.ok(body.includes("output.output = text +"), "does not fold the line into the output")
})

test("the per-prompt hook carries the session id, so it does not repeat itself", () => {
  const source = readFileSync(new URL("../index.js", import.meta.url), "utf8")
  const at = source.indexOf('"experimental.chat.messages.transform"')
  const body = source.slice(at, source.indexOf('"experimental.session.compacting"'))
  assert.ok(body.includes("session_id: key"), "the per-prompt payload carries no session id")
})

test("mcpWired reads the entry the installer writes, comments and all", () => {
  const config = `{
  // deja was wired by \`deja install opencode\`
  "mcp": {
    "deja": {"type":"local","command":["/usr/local/bin/deja","mcp"]}
  }
}`
  assert.equal(mcpWired(config), true)
  assert.equal(mcpWired(`{"mcp": {"other": {}}}`), false)
  // opencode keeps a switched-off server in the file; switched off, it offers
  // nothing, so the package's tools are not a second copy (#3193).
  assert.equal(mcpWired(`{"mcp": {"deja": {"type": "local", "command": ["deja", "mcp"], "enabled": false}}}`), false)
  assert.equal(mcpWired(`{"mcp": {"deja": {"type": "local", "command": ["deja", "mcp"], "enabled": true}}}`), true)
  assert.equal(mcpWired("{}"), false)
  assert.equal(mcpWired("not json"), false)
  assert.equal(mcpWired(""), false)
})

test("stripJSONComments leaves what is inside strings alone", () => {
  assert.equal(stripJSONComments(`{"a":"http://x"} // tail`).trim(), `{"a":"http://x"}`)
  assert.equal(stripJSONComments(`{/* off */"a":1}`), `{"a":1}`)
  assert.equal(stripJSONComments(`{"a":"say \\"//\\" here"}`), `{"a":"say \\"//\\" here"}`)
})

test("an MCP server in the config leaves recall as this package's job", async () => {
  const dir = mkdtempSync(join(tmpdir(), "deja-oc-"))
  mkdirSync(join(dir, "opencode"), { recursive: true })
  writeFileSync(
    join(dir, "opencode", "opencode.json"),
    JSON.stringify({ mcp: { deja: { type: "local", command: ["deja", "mcp"] } } }),
  )
  await withConfigHome(dir, async () => {
    const hooks = await DejaPlugin({ client: quietClient(), directory: dir })
    assert.equal(typeof hooks["experimental.chat.system.transform"], "function")
  })
})

// opencode sends every entry of output.system as its own system message, and a
// strict chat template (vLLM or SGLang serving Qwen) answers a second one with
// "System message must be at the beginning." (#4058)
test("the session digest joins the first system message instead of adding one", async () => {
  const dir = mkdtempSync(join(tmpdir(), "deja-oc-"))
  const bin = join(dir, "deja")
  writeFileSync(
    bin,
    `#!/bin/sh\nif [ "$1" = hook-context ]; then echo '{"hookSpecificOutput":{"additionalContext":"past work"}}'; else echo 0.0.0; fi\n`,
    { mode: 0o755 },
  )
  await withConfigHome(dir, async () => {
    const hooks = await DejaPlugin({ client: quietClient(), directory: dir }, { bin })
    const transform = hooks["experimental.chat.system.transform"]

    const output = { system: ["agent prompt"] }
    await transform({ sessionID: "s1" }, output)
    assert.deepEqual(output.system, ["agent prompt\n\npast work"])

    const empty = { system: [] }
    await transform({ sessionID: "s1" }, empty)
    assert.deepEqual(empty.system, ["past work"])
  })
})

// hook-context reads the session from stdin, as the plugin `deja install
// opencode-auto` writes sends it. Without it deja cannot tell the session it is
// answering from the rest, hands it its own session back and never reads the
// cached digest (#4273).
test("the session digest is asked for with the session id", async () => {
  const dir = mkdtempSync(join(tmpdir(), "deja-oc-"))
  const bin = join(dir, "deja")
  const log = join(dir, "stdin.log")
  writeFileSync(
    bin,
    `#!/bin/sh\nif [ "$1" = hook-context ]; then cat > '${log}'; echo '{}'; else echo 0.0.0; fi\n`,
    { mode: 0o755 },
  )
  await withConfigHome(dir, async () => {
    const hooks = await DejaPlugin({ client: quietClient(), directory: dir }, { bin })
    await hooks["experimental.chat.system.transform"]({ sessionID: "ses_abc123" }, { system: [] })
    assert.deepEqual(JSON.parse(readFileSync(log, "utf8")), { session_id: "ses_abc123", parent_session_id: "", cwd: dir })
  })
})

// The registration decision itself, since the hook tests above cannot see the
// tools: registering those needs opencode's own plugin package, which the host
// provides and the test environment does not.
test("contributions fills the gaps and never repeats the installer", () => {
  assert.deepEqual(contributions({}, {}), { tools: true, recall: true })
  assert.deepEqual(contributions({ mcp: true }, {}), { tools: false, recall: true })
  assert.deepEqual(contributions({ recall: true }, {}), { tools: true, recall: false })
  assert.deepEqual(contributions({ mcp: true, recall: true }, {}), { tools: false, recall: false })
  // The user's own switches still win over an empty machine.
  assert.deepEqual(contributions({}, { tools: false }), { tools: false, recall: true })
  assert.deepEqual(contributions({}, { autoRecall: false }), { tools: true, recall: false })
  assert.deepEqual(contributions(undefined, {}), { tools: true, recall: true })
})

// deja's flag parser reads a query that starts with a dash as a flag, exits,
// and the plugin turns the failed call into "" — which the model receives as
// "nothing in this machine's history", while the sessions that discuss the flag
// sit right there.
test("a query that starts with a dash is not read as a flag", () => {
  assert.deepEqual(argv("search", [], "--no-verify"), ["search", "--", "--no-verify"])
  assert.deepEqual(argv("fix", [], "-race detected"), ["fix", "--", "-race detected"])
  // The plugin's own flags stay ahead of the terminator, or deja reads them as
  // part of the query.
  assert.deepEqual(argv("search", ["--json", "--limit", "5"], "--all-matches"), [
    "search",
    "--json",
    "--limit",
    "5",
    "--",
    "--all-matches",
  ])
})

test("the terminator is sent only when the query needs it", () => {
  // A deja too old to know `--` on this subcommand would otherwise fail on
  // every ordinary query, not just the ones that start with a dash.
  assert.deepEqual(argv("search", ["--json"], "the checkout worker"), [
    "search",
    "--json",
    "the checkout worker",
  ])
  assert.deepEqual(argv("blame", ["--json"], "internal/index/sync.go"), [
    "blame",
    "--json",
    "internal/index/sync.go",
  ])
})

test("every query the plugin sends goes through argv", () => {
  // The rule is worth nothing if one call site passes its text straight
  // through, which is how this got in.
  const source = readFileSync(new URL("../index.js", import.meta.url), "utf8")
  for (const call of source.match(/ask\(\[[^\]]*\]/g) || []) {
    assert.doesNotMatch(call, /String\(args\./, `${call} passes a query to deja without argv()`)
  }
})

// An empty answer is cached so the plugin does not shell out every turn. Its
// reasons are not alike: no history is permanent, a locked index or a call that
// did not get through is over by the next turn. Cached alike, one bad moment
// cost the session all of its memory — driven against the installed plugin, a
// single failed first call left turns two and three silent too.
test("an empty answer is not cached for the life of the session", () => {
  const source = readFileSync(new URL("../index.js", import.meta.url), "utf8")
  const compact = source.replace(/\s+/g, "")
  assert.match(compact, /constemptyRetries=\d/, "no bound on how often it asks again")
  assert.match(
    compact,
    /if\(asks<emptyRetries\)digests\.delete\(key\)/,
    "the cached emptiness is never dropped, so the session cannot recover",
  )
  // And the counter has to be per session, or one session's bad moment spends
  // another's retries.
  assert.match(compact, /empties\.set\(key,asks\)/, "the count is not kept per session")
})

// Everything deja says at the point of an action reached every harness except
// this one: both tool seams were scoped to a tool name, so a read produced
// nothing and the file's history never arrived. Measured on the fixture it was
// built for, the line at the read took a task from 19 tool calls to 7.
test("the after-tool hook carries a file's history back from a read", () => {
  const source = readFileSync(new URL("../index.js", import.meta.url), "utf8")
  const body = source.slice(source.indexOf('"tool.execute.after"'))
  assert.ok(body.includes("args?.filePath"), "does not read the path opencode passes")
  assert.ok(body.includes("hook-tool"), "does not call the point-of-action hook")
  assert.ok(
    body.indexOf("const fpath") < body.indexOf('if (input?.tool !== "bash") return'),
    "the file branch is behind the bash gate, so a read never reaches it",
  )
  assert.ok(body.includes("output.output = ftext"), "the line is not folded into the tool result")
})

// A session the plugin stamped live through hook-prompt was never ended, so it
// stayed out of the next session's MCP recall for twenty minutes (#4546).
// opencode publishes session.idle when a turn is over, and awaits dispose
// before `opencode run` exits.
test("the plugin ends the sessions it stamped, at idle and at dispose", async () => {
  const dir = mkdtempSync(join(tmpdir(), "deja-oc-"))
  const bin = join(dir, "deja")
  const calls = join(dir, "calls")
  writeFileSync(bin, `#!/bin/sh\nif [ "$1" = version ]; then echo 0.0.0; exit 0; fi\nprintf '%s %s\\n' "$1" "$(cat)" >> ${calls}\n`, {
    mode: 0o755,
  })
  const ended = () => {
    let text = ""
    try {
      text = readFileSync(calls, "utf8")
    } catch {}
    return text.split("\n").filter((l) => l.startsWith("hook-session-end "))
  }
  await withConfigHome(dir, async () => {
    const hooks = await DejaPlugin({ client: quietClient(), directory: dir }, { bin })
    await hooks["experimental.chat.messages.transform"](
      { sessionID: "ses_F" },
      { messages: [{ info: { role: "user", sessionID: "ses_F" }, parts: [{ type: "text", text: "the retry loop" }] }] },
    )
    assert.equal(typeof hooks.event, "function", "no event hook: a stamped session is never ended")
    await hooks.event({ event: { type: "session.status", properties: { sessionID: "ses_F", status: { type: "busy" } } } })
    assert.equal(ended().length, 0, "a busy status ended the session")
    await hooks.event({ event: { type: "session.idle", properties: { sessionID: "ses_F" } } })
    assert.deepEqual(ended(), ['hook-session-end ' + JSON.stringify({ session_id: "ses_F", cwd: dir })])
    await hooks["experimental.chat.messages.transform"](
      { sessionID: "ses_G" },
      { messages: [{ info: { role: "user", sessionID: "ses_G" }, parts: [{ type: "text", text: "the flaky test" }] }] },
    )
    rmSync(calls, { force: true })
    assert.equal(typeof hooks.dispose, "function", "no dispose: opencode run exits with the session stamped")
    await hooks.dispose()
    // idle already ended ses_F; dispose ends only what is still live.
    assert.deepEqual(ended(), ['hook-session-end ' + JSON.stringify({ session_id: "ses_G", cwd: dir })])
  })
})

// A task sub-agent's digest and recall led with the session that spawned it,
// which is live and asking through it (#4548). opencode says who the parent is.
test("the plugin names a sub-agent's parent to the digest and the recall", async () => {
  const dir = mkdtempSync(join(tmpdir(), "deja-oc-"))
  const bin = join(dir, "deja")
  const calls = join(dir, "calls")
  writeFileSync(bin, `#!/bin/sh\nif [ "$1" = version ]; then echo 0.0.0; exit 0; fi\nprintf '%s %s\\n' "$1" "$(cat)" >> ${calls}\n`, {
    mode: 0o755,
  })
  const client = {
    ...quietClient(),
    session: { get: async ({ path }) => ({ data: { id: path.id, parentID: path.id === "ses_child" ? "ses_parent" : undefined } }) },
  }
  await withConfigHome(dir, async () => {
    const hooks = await DejaPlugin({ client, directory: dir }, { bin })
    await hooks["experimental.chat.system.transform"]({ sessionID: "ses_child" }, { system: [] })
    await hooks["experimental.chat.messages.transform"](
      { sessionID: "ses_child" },
      { messages: [{ info: { role: "user", sessionID: "ses_child" }, parts: [{ type: "text", text: "find the retry fix" }] }] },
    )
    const lines = readFileSync(calls, "utf8").split("\n")
    for (const hook of ["hook-context", "hook-prompt"]) {
      const line = lines.find((l) => l.startsWith(hook + " "))
      assert.ok(line, `${hook} was not called`)
      const payload = JSON.parse(line.slice(hook.length + 1))
      assert.equal(payload.session_id, "ses_child", hook)
      assert.equal(payload.parent_session_id, "ses_parent", hook)
    }
  })
})

// With the #4546 fix a session is ended at every session.idle and stamped live
// again by the next prompt's hook-prompt. A turn that is only an image has no
// text, and the transform returned before the stamp, so MCP recall in that
// turn could hand the session back to itself (#4573).
test("a prompt with no text still stamps the session live", async () => {
  const dir = mkdtempSync(join(tmpdir(), "deja-oc-"))
  const bin = join(dir, "deja")
  const calls = join(dir, "calls")
  writeFileSync(bin, `#!/bin/sh\nif [ "$1" = version ]; then echo 0.0.0; exit 0; fi\nprintf '%s %s\\n' "$1" "$(cat)" >> ${calls}\n`, {
    mode: 0o755,
  })
  await withConfigHome(dir, async () => {
    const hooks = await DejaPlugin({ client: quietClient(), directory: dir }, { bin })
    const image = { type: "file", mime: "image/png", url: "data:image/png;base64,AAAA" }
    const output = { messages: [{ info: { role: "user", sessionID: "ses_I" }, parts: [image] }] }
    await hooks["experimental.chat.messages.transform"]({ sessionID: "ses_I" }, output)
    const line = readFileSync(calls, "utf8").split("\n").find((l) => l.startsWith("hook-prompt "))
    assert.ok(line, "an image-only turn never reached hook-prompt, so the session was not stamped live")
    assert.equal(JSON.parse(line.slice("hook-prompt ".length)).session_id, "ses_I")
    assert.deepEqual(output.messages[0].parts, [image], "the image part was changed")
  })
})

// opencode builds every model call afresh from its store, so recall added to
// the user's message lasted one call: after the agent's first tool call it was
// gone, and deja, having shown it once, would not send it again (#4786).
test("a question keeps its recall in every call after the first", async () => {
  const dir = mkdtempSync(join(tmpdir(), "deja-oc-"))
  const bin = join(dir, "deja")
  const calls = join(dir, "calls")
  const shown = join(dir, "shown")
  writeFileSync(
    bin,
    `#!/bin/sh\nif [ "$1" = version ]; then echo 0.0.0; exit 0; fi\nin=$(cat)\nprintf '%s %s\\n' "$1" "$in" >> ${calls}\n` +
      `if [ "$1" = hook-prompt ] && [ ! -e ${shown} ]; then touch ${shown}; echo '{"hookSpecificOutput":{"additionalContext":"RECALL-DANA"}}'; fi\n`,
    { mode: 0o755 },
  )
  await withConfigHome(dir, async () => {
    const hooks = await DejaPlugin({ client: quietClient(), directory: dir }, { bin })
    const user = (id, text) => ({ info: { id, role: "user", sessionID: "ses_P" }, parts: [{ type: "text", text }] })
    const reply = { info: { id: "m2", role: "assistant", sessionID: "ses_P" }, parts: [{ type: "text", text: "reading go.mod" }] }
    const call = async (messages) => {
      await hooks["experimental.chat.messages.transform"]({ sessionID: "ses_P" }, { messages })
      return messages
    }
    const first = await call([user("m1", "who reviews the pgx PR?")])
    const afterTool = await call([user("m1", "who reviews the pgx PR?"), reply])
    const nextTurn = await call([user("m1", "who reviews the pgx PR?"), reply, user("m3", "and the bulk import?")])
    for (const [when, msgs] of [["first call", first], ["after a tool", afterTool], ["next turn", nextTurn]]) {
      assert.equal(msgs[0].parts[0].text.split("RECALL-DANA").length - 1, 1, `${when}: the question lost its recall`)
    }
    assert.ok(!nextTurn[2].parts[0].text.includes("RECALL-DANA"), "the next question got the first one's recall")
    const asked = readFileSync(calls, "utf8").split("\n").filter((l) => l.startsWith("hook-prompt "))
    assert.equal(asked.length, 2, "deja was asked again for a question it already answered")
  })
})

test("userTurns keys a message by its id, and by its place where it has none", () => {
  const turns = userTurns([
    { info: { id: "m1", role: "user", sessionID: "s" }, parts: [{ type: "text", text: "a" }] },
    { info: { role: "assistant" }, parts: [] },
    { info: { role: "user", sessionID: "s" }, parts: [{ type: "file" }] },
  ])
  assert.deepEqual(turns.map((u) => u.key), ["m1", "s#1#"])
  assert.equal(turns[1].parts.length, 0)
})

// What a tool returns goes to the model, and search, ctx, blame, fix and how
// print for a person: no frame, and a tag planted in a transcript went through
// as though deja had closed its own block (#5051). Every call inside a tool
// asks for --framed output; the /deja command answers the person and stays
// plain.
test("every agent tool asks deja for framed output", () => {
  const SRC = readFileSync(new URL("../index.js", import.meta.url), "utf8")
  let tools = 0
  for (const m of SRC.matchAll(/argv\("(search|ctx|blame|fix|how|show)"/g)) {
    const before = SRC.slice(0, m.index)
    if (before.lastIndexOf("execute(") < before.lastIndexOf("handler(")) continue
    tools++
    assert.ok(before.endsWith('"--framed", ...'), `${SRC.slice(m.index, m.index + 40)} in a tool is not framed`)
  }
  assert.ok(tools >= 3, `found ${tools} tool calls, so this proves nothing`)
})

// deja_recall ran `search --json`, which carries every hit's matched messages
// whole: 222,536 characters for five hits on a synthetic store, 661,528 on a
// tester's, where the MCP recall tool answers the same question in 4,096
// (#5568). The tool now asks for that page, and pages with --offset.
test("deja_recall asks for the recall page, not search", () => {
  const SRC = readFileSync(new URL("../index.js", import.meta.url), "utf8")
  const start = SRC.indexOf('deja_recall: {')
  const tool = SRC.slice(start, SRC.indexOf('deja_session: {', start))
  assert.ok(start >= 0 && tool.length > 0, "deja_recall is not where this test looks")
  assert.match(tool, /recallArgv\((args|params)\)/)
  assert.doesNotMatch(tool, /"search"|--json/)
  assert.match(tool, /offset/, "the tool takes no offset, so the page's paging line points at nothing")
})

test("recallArgv asks for one page, from the offset given", () => {
  assert.deepEqual(recallArgv({ query: "pgbouncer" }), ["recall", "--limit", "5", "pgbouncer"])
  assert.deepEqual(recallArgv({ query: "pgbouncer", limit: 500, offset: 0 }), ["recall", "--limit", "20", "pgbouncer"])
  assert.deepEqual(recallArgv({ query: "pgbouncer", limit: "3", offset: 6.7 }), [
    "recall", "--limit", "3", "--offset", "6", "pgbouncer",
  ])
  // Junk and negatives fall back to the first page; a dash query still gets
  // the terminator after the flags.
  assert.deepEqual(recallArgv({ query: "--json", offset: -2 }), ["recall", "--limit", "5", "--", "--json"])
  assert.deepEqual(recallArgv({ query: "x", offset: "two" }), ["recall", "--limit", "5", "x"])
})

test("silence past the first page is an old deja, not an empty history", () => {
  assert.match(recallSilence(recallArgv({ query: "x", offset: 5 })), /deja update/)
  assert.equal(recallSilence(recallArgv({ query: "x" })), "Nothing in this machine's history matches that.")
  // An offset JavaScript would print as 1e+21 is one deja cannot parse.
  assert.deepEqual(recallArgv({ query: "x", offset: 1e21 }), ["recall", "--limit", "5", "--offset", "1000000000", "x"])
})

test("resolveDeja searches PATH then wellKnown then bundled without short-circuiting to bare exe", () => {
  const root = mkdtempSync(join(tmpdir(), "deja-oc-resolve-"))
  try {
    const home = join(root, "home")
    const pathDir = join(root, "path")
    const dirWithSameName = join(root, "bad-path")
    const bundledBin = join(root, "bundled", "deja")
    const wkBin = join(home, ".local", "bin", "deja")
    const pathBin = join(pathDir, "deja")
    mkdirSync(join(dirWithSameName, "deja"), { recursive: true })
    mkdirSync(pathDir, { recursive: true })
    mkdirSync(join(home, ".local", "bin"), { recursive: true })
    mkdirSync(join(root, "bundled"), { recursive: true })
    for (const f of [bundledBin, wkBin, pathBin]) {
      writeFileSync(f, "#!/bin/sh\necho ok\n")
      chmodSync(f, 0o755)
    }

    const opts = (envPath) => ({
      env: { PATH: envPath },
      home,
      platform: "linux",
      bundledResolve: () => bundledBin,
    })
    assert.equal(resolveDeja(undefined, { env: { DEJA_BIN: "deja-nonexistent-test-bin-9999", PATH: pathDir }, home, platform: "linux" }), "deja-nonexistent-test-bin-9999")
    assert.equal(resolveDeja("deja-nonexistent-test-bin-9999", { env: { PATH: pathDir }, home, platform: "linux" }), "deja-nonexistent-test-bin-9999")
    assert.equal(resolveDeja(undefined, opts(`${dirWithSameName}${delimiter}${pathDir}`)), pathBin)
    assert.equal(resolveDeja(undefined, opts(dirWithSameName)), wkBin)
    rmSync(wkBin)
    assert.equal(resolveDeja(undefined, opts("")), bundledBin)
    assert.equal(resolveDeja(undefined, { env: { PATH: "" }, home, platform: "linux", bundledResolve: () => "" }), "deja")
    assert.ok(wellKnown(home, "win32", { LOCALAPPDATA: join(home, "AppData", "Local") }).some((p) => p.endsWith("deja.exe")))
  } finally {
    rmSync(root, { recursive: true, force: true })
  }
})

test("tool.execute.after routes built-in grep and glob outputs to hook-tool-after", async () => {
  const dir = mkdtempSync(join(tmpdir(), "deja-oc-search-"))
  const bin = join(dir, "deja")
  const calls = join(dir, "calls")
  writeFileSync(
    bin,
    `#!/bin/sh
if [ "$1" = version ]; then echo 0.0.0; exit 0; fi
body=$(cat)
printf '%s %s\\n' "$1" "$body" >> ${calls}
if [ "$1" = hook-tool-after ]; then
  printf '{"hookSpecificOutput":{"hookEventName":"PostToolUse","additionalContext":"[deja] internal/wire/codec.go (msgpack)"}}\\n'
fi
`,
    { mode: 0o755 },
  )
  try {
    await withConfigHome(dir, async () => {
      const hooks = await DejaPlugin({ client: quietClient(), directory: dir }, { bin })
      const grepOut = { output: "internal/wire/codec.go:12:func Encode() {}\n" }
      await hooks["tool.execute.after"](
        { tool: "grep", sessionID: "oc-grep-1", args: { pattern: "Encode", path: dir } },
        grepOut,
      )
      assert.match(grepOut.output, /\[deja\] internal\/wire\/codec\.go/)

      const globOut = { output: "internal/wire/codec.go\ncmd/deja/hook_tool.go\n" }
      await hooks["tool.execute.after"](
        { tool: "glob", sessionID: "oc-grep-1", args: { pattern: "**/*.go", path: dir } },
        globOut,
      )
      assert.match(globOut.output, /\[deja\] internal\/wire\/codec\.go/)

      const log = readFileSync(calls, "utf8")
        .split("\n")
        .filter((l) => l.startsWith("hook-tool"))
      assert.equal(log.filter((l) => l.startsWith("hook-tool-after ")).length, 2)
      assert.equal(log.filter((l) => l.startsWith("hook-tool ")).length, 0)
    })
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
})
