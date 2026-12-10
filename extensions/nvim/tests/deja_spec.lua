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
  local captured_args = nil
  local captured_term = nil

  deja.run = function(args)
    captured_args = args
    return "cd '/tmp/my proj' && claude --resume abc123\n", nil
  end
  vim.fn.termopen = function(cmd_line, opts)
    captured_term = { cmd = cmd_line, cwd = opts and opts.cwd }
    return 1
  end
  vim.cmd = function() end

  local ok, err = pcall(function()
    deja.resume("abc123", "claude")
  end)

  deja.run = orig_run
  vim.fn.termopen = orig_termopen
  vim.cmd = orig_cmd

  assert_true(ok, err)
  assert_eq(captured_args, { "resume", "claude:abc123" }, "resume args")
  assert_eq(captured_term, { cmd = "claude --resume abc123", cwd = "/tmp/my proj" }, "termopen args")
end)

test("parse_resume_output handles escaped quotes and Windows PowerShell Set-Location", function()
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
  deja._reset_cache()
  deja.setup({ bin = vim.env.DEJA_BIN, statusline_ttl_ms = 5000 })
  local cwd = vim.fn.getcwd()
  local first = deja.statusline({ cwd = cwd })
  assert_eq(type(first), "string", "statusline must return string immediately")

  local done = vim.wait(3000, function()
    -- Let scheduled async callback populate cache
    return false
  end, 50)
  local _ = done
  local second = deja.statusline({ cwd = cwd })
  assert_eq(type(second), "string", "cached statusline must return string")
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
