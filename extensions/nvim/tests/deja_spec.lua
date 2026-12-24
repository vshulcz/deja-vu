-- Headless Neovim test suite for lua/deja.
-- Run from repo root:
--   DEJA_BIN=/path/to/deja HOME=... XDG_DATA_HOME=... XDG_CONFIG_HOME=... DEJA_DATA_DIR=... \
--     nvim --headless -u NONE --cmd "set rtp+=." -l extensions/nvim/tests/deja_spec.lua

local passed = 0
local failed = 0

local function assert_eq(actual, expected, msg)
  if not vim.deep_equal(actual, expected) then
    error(string.format("%s: expected %s, got %s", msg or "assertion failed", vim.inspect(expected), vim.inspect(actual)), 2)
  end
end

local function assert_true(cond, msg)
  if not cond then
    error(msg or "expected truthy value", 2)
  end
end

local function test(name, fn)
  local ok, err = pcall(fn)
  if ok then
    passed = passed + 1
    io.write(string.format("PASS: %s\n", name))
  else
    failed = failed + 1
    io.write(string.format("FAIL: %s\n  %s\n", name, tostring(err)))
  end
end

local deja = require("deja")

test("resolve_bin uses DEJA_BIN and real deja --version works", function()
  local env_bin = vim.env.DEJA_BIN
  assert_true(env_bin and env_bin ~= "", "DEJA_BIN must point to a built deja binary")
  deja._reset_cache()
  deja.setup({ bin = nil })
  assert_eq(deja.resolve_bin(), env_bin, "resolve_bin should prefer DEJA_BIN")

  local out, err = deja.run({ "--version" })
  assert_true(out ~= nil and out ~= "", "deja --version failed: " .. tostring(err))
end)

test("fallback_bins includes Windows WinGet/Scoop and Unix paths", function()
  local win_bins = deja.fallback_bins({
    is_windows = true,
    home = "C:/Users/alice",
    env = {
      LOCALAPPDATA = "C:/Users/alice/AppData/Local",
      SCOOP = "D:/Scoop",
      USERPROFILE = "C:/Users/alice",
    },
  })
  assert_true(vim.tbl_contains(win_bins, "C:/Users/alice/AppData/Local/Programs/deja/deja.exe"), "missing Programs/deja.exe")
  assert_true(vim.tbl_contains(win_bins, "C:/Users/alice/AppData/Local/Microsoft/WinGet/Links/deja.exe"), "missing WinGet Links/deja.exe")
  assert_true(vim.tbl_contains(win_bins, "D:/Scoop/shims/deja.exe"), "missing SCOOP shims/deja.exe")
  assert_true(vim.tbl_contains(win_bins, "C:/Users/alice/scoop/shims/deja.exe"), "missing USERPROFILE scoop shims/deja.exe")

  local unix_bins = deja.fallback_bins({
    is_windows = false,
    home = "/home/alice",
    env = {},
  })
  assert_true(vim.tbl_contains(unix_bins, "/opt/homebrew/bin/deja"), "missing homebrew bin")
  assert_true(vim.tbl_contains(unix_bins, "/home/alice/.local/bin/deja"), "missing ~/.local/bin/deja")
end)

test("M.resume passes <harness>:<id> instead of --harness", function()
  local orig_run = deja.run
  local orig_termopen = vim.fn.termopen
  local orig_cmd = vim.cmd
  local all_args = {}
  local captured_term = nil

  deja.run = function(args)
    table.insert(all_args, args)
    return "cd '/tmp/my proj' && claude --resume abc123\n", nil
  end
  vim.fn.termopen = function(cmd_line, opts)
    captured_term = { cmd = cmd_line, cwd = opts and opts.cwd }
    return 1
  end
  vim.cmd = function() end

  local ok, err = pcall(function()
    deja.resume("abc123", "claude")
    deja.resume("agent:main:work", "openclaw")
    deja.resume("openclaw:agent:main:work", "openclaw")
  end)

  deja.run = orig_run
  vim.fn.termopen = orig_termopen
  vim.cmd = orig_cmd

  assert_true(ok, err)
  assert_eq(all_args[1], { "resume", "claude:abc123" }, "resume args")
  assert_eq(all_args[2], { "resume", "openclaw:agent:main:work" }, "colon-bearing session id gets harness prefix")
  assert_eq(all_args[3], { "resume", "openclaw:agent:main:work" }, "already prefixed session id is not doubled")
  assert_eq(captured_term, { cmd = "claude --resume abc123", cwd = "/tmp/my proj" }, "termopen args")
end)

test("CodeCompanion qualifies handoffs and treats recall queries as text", function()
  local extension = require("codecompanion._extensions.deja")
  local chat = { slash_commands = {}, editor_context = {} }
  local orig_config = package.loaded["codecompanion.config"]
  local orig_notify = vim.notify
  local orig_run, orig_pick, orig_input = deja.run, deja.pick, vim.ui.input
  local calls = {}
  package.loaded["codecompanion.config"] = { interactions = { chat = chat } }
  deja.run = function(args)
    table.insert(calls, args)
    return "digest"
  end
  vim.notify = function() end
  vim.ui.input = function(_, callback) callback("") end
  deja.pick = function(opts)
    opts.on_choice({ harness = "openclaw", id = "agent:main:work" })
    opts.on_choice({ harness = "codex", id = "codex:abc" })
    opts.on_choice({ id = "abc" })
  end

  local ok, err = pcall(function()
    extension.setup()
    chat.slash_commands.deja.callback({})
    chat.editor_context.deja.callback({ target = "--no-hook" })
    extension.exports.recall(" -race ")
  end)

  package.loaded["codecompanion.config"] = orig_config
  vim.notify = orig_notify
  deja.run, deja.pick, vim.ui.input = orig_run, orig_pick, orig_input
  assert_true(ok, err)
  assert_eq(calls[1], { "handoff", "openclaw:agent:main:work" }, "colon-bearing ID")
  assert_eq(calls[2], { "handoff", "codex:abc" }, "already qualified ID")
  assert_eq(calls[3], { "handoff", "abc" }, "no harness")
  assert_eq(calls[4], { "recall", "--", "--no-hook" }, "editor context")
  assert_eq(calls[5], { "recall", "--", "-race" }, "exported recall")
end)

test("parse_resume_output handles escaped quotes and Windows PowerShell Set-Location", function()
  local cmd0, cwd0 = deja.parse_resume_output("cd '/tmp/bob'\"'\"'s dir' && claude --resume abc\n")
  assert_eq(cwd0, "/tmp/bob's dir", "POSIX shellQuote apostrophe cwd")
  assert_eq(cmd0, "claude --resume abc", "POSIX shellQuote command")

  local cmd1, cwd1 = deja.parse_resume_output("cd '/Users/o'\\''brien/proj' && claude --resume abc\n")
  assert_eq(cwd1, "/Users/o'brien/proj", "POSIX escaped single-quote cwd")
  assert_eq(cmd1, "claude --resume abc", "POSIX command")

  local cmd2, cwd2 = deja.parse_resume_output('cd "/tmp/a \\"b\\"/proj" && codex resume 123\n')
  assert_eq(cwd2, '/tmp/a "b"/proj', "POSIX escaped double-quote cwd")
  assert_eq(cmd2, "codex resume 123", "POSIX double-quote command")

  local ps_line = [[powershell.exe -NoProfile -Command "Set-Location -LiteralPath 'C:\Users\O''Brien\proj' -ErrorAction Stop; claude --resume xyz"]]
  local cmd3, cwd3 = deja.parse_resume_output(ps_line)
  assert_eq(cwd3, [[C:\Users\O'Brien\proj]], "PowerShell escaped single-quote cwd")
  assert_eq(cmd3, "claude --resume xyz", "PowerShell command")

  local curly = "\226\128\152\226\128\153\226\128\154\226\128\155"
  local ps_curly = string.format(
    [[powershell.exe -NoProfile -Command "Set-Location -LiteralPath 'C:\Users\a%sb' -ErrorAction Stop; codex resume q1"]],
    "\226\128\152\226\128\152\226\128\153\226\128\153\226\128\154\226\128\154\226\128\155\226\128\155"
  )
  local cmd_curly, cwd_curly = deja.parse_resume_output(ps_curly)
  assert_eq(cwd_curly, "C:\\Users\\a" .. curly .. "b", "PowerShell doubled curly single quotes")
  assert_eq(cmd_curly, "codex resume q1", "PowerShell curly command")

  local cmd4, cwd4 = deja.parse_resume_output("# comment\ncodex resume bare\n")
  assert_eq(cwd4, nil, "bare command has nil cwd")
  assert_eq(cmd4, "codex resume bare", "bare command")
end)

test("M.blame and M.fix separate user arguments with --", function()
  local orig_run_json = deja.run_json
  local orig_run = deja.run
  local blame_calls = {}
  local fix_calls = {}

  deja.run_json = function(args)
    table.insert(blame_calls, args)
    return {}, nil
  end
  deja.run = function(args)
    table.insert(fix_calls, args)
    return "no fix", nil
  end

  local buf = vim.api.nvim_create_buf(false, true)
  vim.api.nvim_set_current_buf(buf)
  vim.api.nvim_buf_set_name(buf, "-dash-file.lua")
  vim.api.nvim_buf_set_lines(buf, 0, -1, false, { "local x = 1" })

  local ok, err = pcall(function()
    deja.blame()
    deja.fix("-flag-like-error")
  end)

  deja.run_json = orig_run_json
  deja.run = orig_run
  vim.api.nvim_buf_delete(buf, { force = true })

  assert_true(ok, err)
  assert_true(#blame_calls >= 1, "expected blame call")
  assert_eq(blame_calls[1][1], "blame", "blame subcommand")
  assert_eq(blame_calls[1][2], "--json", "blame --json")
  assert_eq(blame_calls[1][3], "--", "blame -- guard")
  assert_eq(fix_calls[1], { "fix", "--", "-flag-like-error" }, "fix -- guard")
end)

test("M.statusline caches per-cwd asynchronously without blocking", function()
  local orig_system = vim.system
  local orig_jobstart = vim.fn.jobstart
  local spawn_count = 0
  local tmp_cwd = vim.fn.tempname()

  vim.system = function(cmd, opts, on_exit)
    spawn_count = spawn_count + 1
    assert_eq(cmd[2], "statusline", "expected statusline subcommand")
    vim.defer_fn(function()
      on_exit({ code = 0, stdout = "deja: 3 sessions\n", stderr = "" })
    end, 20)
  end

  local ok, err = pcall(function()
    deja._reset_cache()
    deja.setup({ bin = vim.env.DEJA_BIN, statusline_ttl_ms = 60000 })

    local first = deja.statusline({ cwd = tmp_cwd })
    assert_eq(first, "", "initial statusline call should be non-blocking")
    assert_eq(spawn_count, 1, "first call should spawn once")

    local populated = vim.wait(2000, function()
      return deja.statusline({ cwd = tmp_cwd }) == "deja: 3 sessions"
    end, 20)
    assert_true(populated, "statusline cache should populate asynchronously")

    local second = deja.statusline({ cwd = tmp_cwd })
    assert_eq(second, "deja: 3 sessions", "second call should return cached text")
    assert_eq(spawn_count, 1, "second call within TTL must not spawn a new process")
  end)

  vim.system = orig_system
  vim.fn.jobstart = orig_jobstart
  deja._reset_cache()
  assert_true(ok, err)
end)

test("open_float clamps dimensions within vim.o.columns and vim.o.lines", function()
  local orig_cols = vim.o.columns
  local orig_lines = vim.o.lines
  vim.o.columns = 40
  vim.o.lines = 10

  local buf, win = deja.open_float({ "line 1", "line 2" }, { title = "narrow" })
  local cfg = vim.api.nvim_win_get_config(win)
  assert_true(cfg.width <= 38, "width exceeded narrow columns: " .. tostring(cfg.width))
  assert_true(cfg.height <= 8, "height exceeded short lines: " .. tostring(cfg.height))

  vim.api.nvim_win_close(win, true)
  if vim.api.nvim_buf_is_valid(buf) then
    vim.api.nvim_buf_delete(buf, { force = true })
  end
  vim.o.columns = orig_cols
  vim.o.lines = orig_lines
end)

test("real deja binary handles search -- and blame -- without flag errors", function()
  local out, err = deja.run_json({ "last", "5", "--json" })
  assert_true(out ~= nil, "deja last --json failed: " .. tostring(err))

  local search_out, search_err = deja.run_json({ "search", "--json", "--", "-nonexistent-flag" })
  assert_true(search_out ~= nil, "deja search -- -nonexistent-flag failed: " .. tostring(search_err))
end)

io.write(string.format("\nSummary: %d passed, %d failed\n", passed, failed))
if failed > 0 then
  vim.cmd("cq 1")
end
vim.cmd("qall!")
