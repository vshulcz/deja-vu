"use strict";

const assert = require("node:assert/strict");
const Module = require("node:module");
const path = require("node:path");
const { test } = require("node:test");

const EXTENSION_PATH = path.resolve(__dirname, "..", "extension.js");

function loadExtensionWithMocks({ execFileImpl, workspaceFolders = [], resolvedBin = "deja" }) {
  const registeredCommands = new Map();
  const createdItems = [];
  const createdTerminals = [];
  const execCalls = [];
  let itemDisposed = false;
  let cmdDisposed = false;

  const vscodeMock = {
    StatusBarAlignment: { Left: 1, Right: 2 },
    window: {
      createStatusBarItem(id, alignment, priority) {
        const item = {
          id,
          alignment,
          priority,
          name: "",
          command: "",
          text: "",
          tooltip: "",
          shown: false,
          hidden: false,
          showCalls: 0,
          hideCalls: 0,
          show() {
            this.shown = true;
            this.hidden = false;
            this.showCalls += 1;
          },
          hide() {
            this.hidden = true;
            this.shown = false;
            this.hideCalls += 1;
          },
          dispose() {
            itemDisposed = true;
          },
        };
        createdItems.push(item);
        return item;
      },
      createTerminal(name) {
        const term = {
          name,
          shown: false,
          sent: [],
          show() {
            this.shown = true;
          },
          sendText(text) {
            this.sent.push(text);
          },
        };
        createdTerminals.push(term);
        return term;
      },
    },
    commands: {
      registerCommand(id, handler) {
        registeredCommands.set(id, handler);
        return {
          dispose() {
            cmdDisposed = true;
          },
        };
      },
    },
    workspace: {
      workspaceFolders,
    },
  };

  const childProcessMock = {
    execFile(exe, args, opts, cb) {
      let stdinEndedWith = null;
      const child = {
        stdin: {
          on() {},
          end(data) {
            stdinEndedWith = data;
          },
        },
      };
      execCalls.push({ exe, args, opts, getStdin: () => stdinEndedWith });
      if (execFileImpl) {
        execFileImpl(exe, args, opts, cb, child);
      }
      return child;
    },
  };

  const resolveMock = {
    resolveDejaBinary: () => resolvedBin,
    formatStatsCommand: require("../resolve.js").formatStatsCommand,
  };

  const origLoad = Module._load;
  delete require.cache[EXTENSION_PATH];
  Module._load = function (request, parent, isMain) {
    if (request === "vscode") return vscodeMock;
    if (request === "child_process") return childProcessMock;
    if (parent && parent.filename === EXTENSION_PATH && request === "./resolve.js") {
      return resolveMock;
    }
    return origLoad.apply(this, arguments);
  };

  let ext;
  try {
    ext = require(EXTENSION_PATH);
  } finally {
    Module._load = origLoad;
  }

  return {
    ext,
    registeredCommands,
    createdItems,
    createdTerminals,
    execCalls,
    isDisposed: () => ({ itemDisposed, cmdDisposed }),
  };
}

function disposeContext(context) {
  for (const sub of context.subscriptions) {
    if (sub && typeof sub.dispose === "function") {
      sub.dispose();
    }
  }
}

test("activate registers deja.installOrStats and prompts install on ENOENT", () => {
  const { ext, registeredCommands, createdItems, createdTerminals, execCalls, isDisposed } = loadExtensionWithMocks({
    resolvedBin: process.platform === "win32" ? "deja.exe" : "deja",
    workspaceFolders: [{ uri: { fsPath: "/tmp/my-repo" } }],
    execFileImpl(_exe, _args, _opts, cb) {
      const err = new Error("spawn deja ENOENT");
      err.code = "ENOENT";
      cb(err, "");
    },
  });

  const context = { subscriptions: [] };
  ext.activate(context);
  try {
    assert.equal(createdItems.length, 1);
    const item = createdItems[0];
    assert.equal(item.id, "deja.status");
    assert.equal(item.name, "deja");
    assert.equal(item.command, "deja.installOrStats");
    assert.equal(item.text, "deja: click to install");
    assert.equal(
      item.tooltip,
      "Install deja-vu local cross-agent memory (npx -y @vshulcz/deja-vu install --auto)",
    );
    assert.equal(item.shown, true);
    assert.equal(execCalls.length, 1);
    assert.deepEqual(execCalls[0].args, ["statusline"]);
    assert.equal(execCalls[0].getStdin(), JSON.stringify({ cwd: "/tmp/my-repo" }));

    assert.ok(registeredCommands.has("deja.installOrStats"));
    registeredCommands.get("deja.installOrStats")();
    assert.equal(createdTerminals.length, 1);
    assert.equal(createdTerminals[0].name, "deja-vu");
    assert.equal(createdTerminals[0].shown, true);
    assert.deepEqual(createdTerminals[0].sent, ["npx -y @vshulcz/deja-vu install --auto"]);
    assert.equal(context.subscriptions.length, 3);
  } finally {
    disposeContext(context);
  }
  assert.deepEqual(isDisposed(), { itemDisposed: true, cmdDisposed: true });
});

test("activate displays compacted stats and opens quoted stats command when binary exists", () => {
  const binPath = "C:\\Program Files\\deja\\bin\\deja.exe";
  const { ext, registeredCommands, createdItems, createdTerminals } = loadExtensionWithMocks({
    resolvedBin: binPath,
    execFileImpl(_exe, _args, _opts, cb) {
      cb(null, "\x1b[32mdeja · 42 sessions · 3 earlier (7d) (~2×, 12ms)\x1b[0m\nignored");
    },
  });

  const context = { subscriptions: [] };
  ext.activate(context);
  try {
    const item = createdItems[0];
    assert.equal(item.shown, true);
    assert.equal(item.tooltip, "deja · 42 sessions · 3 earlier (7d)");
    assert.equal(item.text, "deja · 42 sessions · 3 earlier");

    registeredCommands.get("deja.installOrStats")();
    assert.equal(createdTerminals.length, 1);
    assert.equal(createdTerminals[0].shown, true);
    const expectedCmd =
      process.platform === "win32"
        ? '"C:\\Program Files\\deja\\bin\\deja.exe" stats'
        : "'C:\\Program Files\\deja\\bin\\deja.exe' stats";
    assert.deepEqual(createdTerminals[0].sent, [expectedCmd]);
  } finally {
    disposeContext(context);
  }
});

test("activate hides status bar item on non-ENOENT error or empty output", () => {
  const { ext, createdItems } = loadExtensionWithMocks({
    execFileImpl(_exe, _args, _opts, cb) {
      cb(new Error("boom"), "");
    },
  });

  const context = { subscriptions: [] };
  ext.activate(context);
  try {
    const item = createdItems[0];
    assert.equal(item.hidden, true);
    assert.equal(item.hideCalls, 1);
  } finally {
    disposeContext(context);
  }
});

test("compactStatusLine strips ANSI, speedup badge, and truncates to 3 segments", () => {
  const { ext } = loadExtensionWithMocks({});
  assert.deepEqual(ext.compactStatusLine(""), { full: "", text: "" });
  assert.deepEqual(
    ext.compactStatusLine("\x1b[36mdeja · 10 sessions · 5 earlier from last week (~4×)\x1b[0m"),
    {
      full: "deja · 10 sessions · 5 earlier from last week",
      text: "deja · 10 sessions · 5 earlier",
    },
  );
  assert.doesNotThrow(() => ext.deactivate());
});
