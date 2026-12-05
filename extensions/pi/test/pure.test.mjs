import { test } from "node:test"
import assert from "node:assert/strict"
import { execFileSync } from "node:child_process"
import { chmodSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { delimiter, join } from "node:path"
import { fileURLToPath } from "node:url"
import { argv, branchCompactionKey, branchHoldsRecall, contextText, installerExtensionPath, installerExtensionPaths, resolveDeja, sessionKey, wellKnown } from "../lib.mjs"

test("the installer's extension is looked for where the installer writes it", () => {
  assert.equal(installerExtensionPath("/home/u"), "/home/u/.pi/agent/extensions/deja.ts")
})

test("PI_CODING_AGENT_DIR moves the installer's extension with pi", () => {
  assert.equal(installerExtensionPath("/home/u", { PI_CODING_AGENT_DIR: "/srv/pi" }), "/srv/pi/extensions/deja.ts")
  assert.equal(installerExtensionPath("/home/u", { PI_CODING_AGENT_DIR: "~/alt" }), "/home/u/alt/extensions/deja.ts")
  assert.equal(installerExtensionPath("/home/u", { PI_CODING_AGENT_DIR: "" }), "/home/u/.pi/agent/extensions/deja.ts")
})

test("hook-context is read in both shapes deja prints", () => {
  assert.deepEqual(contextText('{"hookSpecificOutput":{"additionalContext":"digest"},"systemMessage":"deja recalled 2"}'), { context: "digest", receipt: "deja recalled 2" })
  assert.deepEqual(contextText("bare text"), { context: "bare text", receipt: "" })
  assert.deepEqual(contextText(""), { context: "", receipt: "" })
})

test("a query that starts with a dash gets the flag terminator", () => {
  assert.deepEqual(argv("search", [], "--json"), ["search", "--", "--json"])
  assert.deepEqual(argv("search", [], "pgbouncer"), ["search", "pgbouncer"])
})

test("the session key is what pi keeps on the session manager", () => {
  // pi 0.73 / omp 18: the event carries prompt and images only, the context a
  // sessionManager — the shapes the installer's extension reads (#3179).
  assert.equal(sessionKey({ prompt: "why" }, { sessionManager: { getSessionId: () => "s1" } }), "s1")
  assert.equal(sessionKey({ prompt: "why" }, { sessionManager: { sessionId: "s2" } }), "s2")
  assert.equal(sessionKey({ sessionId: "e1" }, { session: { id: "c1" } }), "e1")
  assert.equal(sessionKey({}, { session: { id: "c1" } }), "c1")
  assert.equal(sessionKey({}, {}), "")
})

test("the package stands down for either host's installed extension", () => {
  // omp runs this same package, and `deja install omp-auto` writes its
  // extension elsewhere — checking pi's path alone left both running, so the
  // recall went in twice and /deja was registered twice (#3180).
  assert.deepEqual(installerExtensionPaths("/home/u"), [
    "/home/u/.pi/agent/extensions/deja.ts",
    "/home/u/.omp/agent/extensions/deja/index.js",
  ])
})

// pi loads index.ts by stripping its types, and a module that does not compile
// never registers a single handler: the whole extension is silently gone.
// npm test is what runs on every change, so the load is checked here too.
test("index.ts loads under node's type stripping, the way pi loads it", () => {
  const dir = fileURLToPath(new URL("..", import.meta.url))
  const out = execFileSync(
    process.execPath,
    ["--experimental-strip-types", "--no-warnings", "-e", "const m = await import('./index.ts'); console.log(typeof m.default)"],
    { cwd: dir, encoding: "utf8" },
  )
  assert.equal(out.trim(), "function")
})

test("a branch holds recall when pi still sends the block to the model", () => {
  const block = { type: "custom_message", customType: "deja-recall", id: "b" }
  assert.equal(branchHoldsRecall([]), false)
  assert.equal(branchHoldsRecall([{ type: "message", id: "a" }, block]), true)
  assert.equal(branchHoldsRecall([{ type: "custom_message", customType: "other" }]), false)
  // Gone with a compaction, unless the compaction kept it.
  assert.equal(branchHoldsRecall([block, { type: "compaction" }]), false)
  assert.equal(branchHoldsRecall([block, { type: "message", id: "c" }, { type: "compaction", firstKeptEntryId: "c" }]), false)
  assert.equal(branchHoldsRecall([{ type: "message", id: "a" }, block, { type: "compaction", firstKeptEntryId: "a" }]), true)
  assert.equal(branchHoldsRecall([block, { type: "compaction", firstKeptEntryId: "b" }]), true)
})

test("only the marked digest counts once a branch has one", () => {
  const digest = { type: "custom_message", customType: "deja-recall", id: "a1", details: { digest: true } }
  const recall = { type: "custom_message", customType: "deja-recall", id: "a3" }
  // The issue's branch: digest, prompt, prompt recall, prompt, then a
  // compaction that kept the prompt recall and not the digest (#5314).
  const compacted = [digest, { type: "message", id: "a2" }, recall, { type: "message", id: "a4" }, { type: "compaction", firstKeptEntryId: "a3" }]
  assert.equal(branchHoldsRecall(compacted), false)
  // Kept from the digest on, it still holds one.
  assert.equal(branchHoldsRecall([digest, recall, { type: "compaction", firstKeptEntryId: "a1" }]), true)
  // A resume with no compaction holds the digest.
  assert.equal(branchHoldsRecall([digest, { type: "message", id: "a2" }, recall]), true)
  // A branch written before the mark: any block of ours counts, as before.
  assert.equal(branchHoldsRecall([{ type: "message", id: "a2" }, recall, { type: "compaction", firstKeptEntryId: "a3" }]), true)
})

test("branchCompactionKey distinguishes empty branches and each compaction generation", () => {
  assert.equal(branchCompactionKey([]), "0")
  assert.equal(branchCompactionKey([{ type: "message", id: "m1" }]), "0")
  assert.equal(
    branchCompactionKey([
      { type: "message", id: "m1" },
      { type: "compaction", id: "c1", firstKeptEntryId: "m1" },
    ]),
    "c:1:c1:m1",
  )
  assert.notEqual(
    branchCompactionKey([
      { type: "message", id: "m1" },
      { type: "compaction", id: "c1", firstKeptEntryId: "m1" },
      { type: "message", id: "m2" },
      { type: "compaction", id: "c2", firstKeptEntryId: "m2" },
    ]),
    "c:1:c1:m1",
  )
})

test("resolveDeja searches PATH then wellKnown then bundled without short-circuiting to bare exe", () => {
  const dir = mkdtempSync(join(tmpdir(), "pi-resolve-"))
  try {
    const exe = process.platform === "win32" ? "deja.exe" : "deja"
    const dirNamedDeja = join(dir, "path-dir")
    mkdirSync(join(dirNamedDeja, exe), { recursive: true })

    const pathHitDir = join(dir, "path-bin")
    mkdirSync(pathHitDir, { recursive: true })
    const pathBin = join(pathHitDir, exe)
    writeFileSync(pathBin, "#!/bin/sh\nexit 0\n")
    if (process.platform !== "win32") chmodSync(pathBin, 0o755)

    const emptyHome = join(dir, "empty-home")
    const fakeBundled = join(dir, "bundled", exe)
    mkdirSync(join(dir, "bundled"), { recursive: true })
    writeFileSync(fakeBundled, "#!/bin/sh\nexit 0\n")
    if (process.platform !== "win32") chmodSync(fakeBundled, 0o755)

    assert.equal(resolveDeja("deja-nonexistent-test-bin-9999", { env: { PATH: pathHitDir }, home: emptyHome, bundledResolve: () => fakeBundled }), "deja-nonexistent-test-bin-9999")
    assert.equal(resolveDeja(undefined, { env: { DEJA_BIN: join(dir, "missing-bin", exe), PATH: `${dirNamedDeja}${delimiter}${pathHitDir}` }, home: emptyHome, bundledResolve: () => fakeBundled }), pathBin)
    assert.equal(resolveDeja(undefined, { env: { PATH: dirNamedDeja }, home: emptyHome, bundledResolve: () => fakeBundled }), fakeBundled)
    const winWellKnown = wellKnown("C:\\Users\\alex", "win32", { LOCALAPPDATA: "C:\\Users\\alex\\AppData\\Local" })
    assert.ok(winWellKnown.some((p) => p.endsWith("deja\\bin\\deja.exe") || p.endsWith("deja/bin/deja.exe")))
  } finally {
    rmSync(dir, { recursive: true, force: true })
  }
})
