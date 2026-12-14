#!/usr/bin/env node
// Runs one deja hook with Grok's payload on stdin. hooks.json names the same
// five hooks `deja install grok-auto` writes, with the subcommand as the
// argument. Grok discards what SessionStart and UserPromptSubmit print (its
// hook guide, and a 1.0.41 session's chat_history.jsonl held none of it), so
// those two run for their side effects: the index starts warming, the session
// is stamped live. PreToolUse is where deja still speaks, through a spawned
// agent's updatedInput, and PostToolUse carries the fix pair to the model with
// a failed command's result. With no argument this is hook-prompt, which is
// what it ran before it took one.
//
// Silence is the normal case, and nothing here may cost a turn: every failure
// exits 0 with no output, which Grok treats as "nothing to add".

import { spawn } from "node:child_process"
import { hookArgs, installerOwns, resolveDeja } from "../lib.mjs"

const TIMEOUT_MS = 20000
const MAX_BYTES = 32 * 1024 * 1024

async function main() {
  // `deja install grok-auto` writes the same hook into ~/.grok/hooks/deja.json.
  // Grok runs every file in that directory, so without this the user reads the
  // same recall twice on every prompt.
  if (installerOwns("hook")) return

  const payload = await readStdin()
  if (!payload.trim()) return

  const out = await run(resolveDeja(), hookArgs(process.argv.slice(2)), payload)
  if (out.trim()) process.stdout.write(out)
}

function readStdin() {
  return new Promise((resolve) => {
    let chunks = []
    let bytes = 0
    let settled = false
    const done = (value) => {
      if (settled) return
      settled = true
      chunks = []
      resolve(value)
    }
    if (process.stdin.isTTY) {
      done("")
      return
    }
    process.stdin.on("data", (chunk) => {
      if (settled) return
      bytes += chunk.length
      if (bytes > MAX_BYTES) {
        done("")
        process.stdin.destroy()
        return
      }
      chunks.push(chunk)
    })
    process.stdin.on("end", () => {
      if (!settled) done(Buffer.concat(chunks, bytes).toString("utf8"))
    })
    process.stdin.on("error", () => done(""))
  })
}

function run(bin, args, input) {
  return new Promise((resolve) => {
    let chunks = []
    let bytes = 0
    let settled = false
    let timer
    let child
    const done = (value) => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      chunks = []
      resolve(value)
    }
    const abort = () => {
      if (settled) return
      done("")
      child.kill("SIGKILL")
      child.stdin.destroy()
      child.stdout.destroy()
    }
    try {
      child = spawn(bin, args, { windowsHide: true, stdio: ["pipe", "pipe", "ignore"] })
    } catch {
      done("")
      return
    }
    timer = setTimeout(abort, TIMEOUT_MS)
    child.stdout.on("data", (chunk) => {
      if (settled) return
      bytes += chunk.length
      if (bytes > MAX_BYTES) {
        abort()
        return
      }
      chunks.push(chunk)
    })
    child.stdout.on("error", abort)
    child.on("error", () => done(""))
    child.on("close", (code) => {
      if (!settled) done(code === 0 ? Buffer.concat(chunks, bytes).toString("utf8") : "")
    })
    child.stdin.on("error", () => {})
    child.stdin.end(input)
  })
}

main().catch(() => {})
