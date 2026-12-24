
"use strict";

const assert = require("node:assert/strict");
const Module = require("node:module");
const { test } = require("node:test");

function loadExtension(execFileImpl) {
  const extensionPath = require.resolve("../extension.js");
  const originalLoad = Module._load;
  const registeredCommands = new Map();
  const terminals = [];
  const statusItems = [];

  const vscode = {
    StatusBarAlignment: { Right: 2 },
    window: {
      createStatusBarItem() {
        const item = {
          showCount: 0,
          hideCount: 0,
          show() {
            this.showCount++;
          },
          hide() {
            this.hideCount++;
          },
          dispose() {},
        };
        statusItems.push(item);
        return item;
      },
      createTerminal(name) {
        const terminal = {
          name,
          shown: false,
          sentText: [],
          show() {
            this.shown = true;
          },
          sendText(text, addNewLine = true) {
            this.addNewLine = addNewLine;
            this.sentText.push(text);
          },
        };
        terminals.push(terminal);
        return terminal;
      },
    },
    commands: {
      registerCommand(name, callback) {
        registeredCommands.set(name, callback);
        return { dispose() {} };
      },
    },
    workspace: {
      workspaceFolders: [
        { uri: { fsPath: "C:\\Users\\alex\\project" } },
      ],
    },
  };

  Module._load = function (request, parent, isMain) {
    if (request === "vscode") return vscode;

    if (request === "child_process") {
      return {
        ...originalLoad.call(this, request, parent, isMain),
        execFile: execFileImpl,
      };
    }

    return originalLoad.call(this, request, parent, isMain);
  };

  delete require.cache[extensionPath];

  try {
    const extension = require(extensionPath);

    return {
      extension,
      vscode,
      registeredCommands,
      terminals,
      statusItems,
      activate(context = { subscriptions: [] }) {
        const originalSetInterval = global.setInterval;
        const originalClearInterval = global.clearInterval;

        global.setInterval = () => 123;
        global.clearInterval = () => {};

        try {
          extension.activate(context);
          return context;
        } finally {
          global.setInterval = originalSetInterval;
          global.clearInterval = originalClearInterval;
        }
      },
    };
  } finally {
    Module._load = originalLoad;
    delete require.cache[extensionPath];
  }
}

test("registers the deja install-or-stats command", () => {
  const app = loadExtension((_exe, _args, _options, callback) => {
    callback(null, "5 sessions");
    return { stdin: { on() {}, end() {} } };
  });

  app.activate();

  assert.ok(app.registeredCommands.has("deja.installOrStats"));
  assert.equal(app.statusItems.length, 1);
  assert.equal(app.statusItems[0].command, "deja.installOrStats");
});

test("shows installation guidance when the deja binary is missing", () => {
  const app = loadExtension((_exe, _args, _options, callback) => {
    const error = new Error("Executable not found");
    error.code = "ENOENT";
    callback(error, "");
    return { stdin: { on() {}, end() {} } };
  });

  app.activate();

  const item = app.statusItems[0];

  assert.equal(item.text, "deja: stage install");
  assert.match(item.tooltip, /npx -y @vshulcz\/deja-vu install --auto/);
  assert.equal(item.showCount, 1);
});

test("clicking the command stages the install when the binary is missing", () => {
  const app = loadExtension((_exe, _args, _options, callback) => {
    const error = new Error("Executable not found");
    error.code = "ENOENT";
    callback(error, "");
    return { stdin: { on() {}, end() {} } };
  });

  app.activate();

  const command = app.registeredCommands.get("deja.installOrStats");
  assert.ok(command);

  command();

  assert.equal(app.terminals.length, 1);
  assert.equal(app.terminals[0].name, "deja-vu");
  assert.equal(app.terminals[0].shown, true);
  assert.equal(app.terminals[0].addNewLine, false);
  assert.deepEqual(app.terminals[0].sentText, [

    "npx -y @vshulcz/deja-vu install --auto",
  ]);
});

test("clicking the command runs deja stats when the binary is installed", () => {
  const app = loadExtension((_exe, _args, _options, callback) => {
    callback(null, "5 sessions");
    return { stdin: { on() {}, end() {} } };
  });

  app.activate();

  const command = app.registeredCommands.get("deja.installOrStats");
  assert.ok(command);

  command();

  assert.equal(app.terminals.length, 1);
  assert.equal(app.terminals[0].shown, true);
  assert.equal(app.terminals[0].sentText.length, 1);
  assert.match(app.terminals[0].sentText[0], /deja(?:\.exe)? stats$/);
});
