local M = {}

M.config = {
  bin = nil,
  limit = 40,
  picker = "auto",
  project_scoped = false,
  keymaps = false,
  statusline_ttl_ms = 5000,
}

local cached_bin = nil
local statusline_cache = {}

local function now_ms()
  local uv = vim.uv or vim.loop
  if uv and uv.now then
    return uv.now()
  end
  return math.floor(vim.fn.reltimefloat(vim.fn.reltime()) * 1000)
end

local function is_windows()
  return vim.fn.has("win32") == 1 or vim.fn.has("win64") == 1
end

function M._reset_cache()
  cached_bin = nil
  statusline_cache = {}
end

function M.fallback_bins(opts)
  opts = opts or {}
  local win = opts.is_windows
  if win == nil then
    win = is_windows()
  end
  local env = opts.env or vim.env
  local home = opts.home or env.HOME or vim.fn.expand("~") or ""
  local bins = {}
  if win then
    if home ~= "" then
      table.insert(bins, home .. "/.local/bin/deja.exe")
      table.insert(bins, home .. "/go/bin/deja.exe")
      table.insert(bins, home .. "/.cargo/bin/deja.exe")
    end
    local local_app_data = env.LOCALAPPDATA
    if local_app_data and local_app_data ~= "" then
      table.insert(bins, local_app_data .. "/Programs/deja/deja.exe")
      table.insert(bins, local_app_data .. "/Microsoft/WinGet/Links/deja.exe")
    end
    local scoop = env.SCOOP
    if scoop and scoop ~= "" then
      table.insert(bins, scoop .. "/shims/deja.exe")
    end
    local user_profile = (env.USERPROFILE and env.USERPROFILE ~= "") and env.USERPROFILE or home
    if user_profile ~= "" then
      table.insert(bins, user_profile .. "/scoop/shims/deja.exe")
    end
  else
    table.insert(bins, "/opt/homebrew/bin/deja")
    table.insert(bins, "/usr/local/bin/deja")
    table.insert(bins, "/home/linuxbrew/.linuxbrew/bin/deja")
    table.insert(bins, "/usr/bin/deja")
    if home ~= "" then
      table.insert(bins, home .. "/.local/bin/deja")
      table.insert(bins, home .. "/go/bin/deja")
      table.insert(bins, home .. "/.cargo/bin/deja")
    end
  end
  return bins
end

function M.resolve_bin()
  if M.config.bin and M.config.bin ~= "" then
    return M.config.bin
  end
  local env_bin = vim.env.DEJA_BIN
  if env_bin and vim.trim(env_bin) ~= "" then
    local trimmed = vim.trim(env_bin)
    if vim.fn.executable(trimmed) == 1 then
      return trimmed
    end
  end
  if cached_bin and vim.fn.executable(cached_bin) == 1 then
    return cached_bin
  end
  local exe_name = is_windows() and "deja.exe" or "deja"
  local exepath = vim.fn.exepath(exe_name)
  if (not exepath or exepath == "") and is_windows() then
    exepath = vim.fn.exepath("deja")
  end
  if exepath and exepath ~= "" then
    cached_bin = exepath
    return cached_bin
  end
  for _, p in ipairs(M.fallback_bins()) do
    if vim.fn.executable(p) == 1 then
      cached_bin = p
      return cached_bin
    end
  end
  return nil
end

function M.run(args, opts)
  opts = opts or {}
  local bin = M.resolve_bin()
  if not bin then
    return nil, "deja binary not found in PATH (install via `brew install deja-vu` or set `opts.bin`)"
  end
  local cmd = { bin }
  vim.list_extend(cmd, args)
  if vim.system then
    local res = vim.system(cmd, { text = true, cwd = opts.cwd }):wait()
    if res.code ~= 0 then
      local err = vim.trim((res.stderr ~= "" and res.stderr) or res.stdout or ("exit " .. tostring(res.code)))
      return nil, err
    end
    return res.stdout or "", nil
  end
  local out = vim.fn.system(cmd)
  if vim.v.shell_error ~= 0 then
    return nil, vim.trim(out or "command failed")
  end
  return out or "", nil
end

function M.run_json(args, opts)
  local out, err = M.run(args, opts)
  if not out then
    return nil, err
  end
  if vim.trim(out) == "" then
    return {}, nil
  end
  local ok, decoded = pcall(vim.json.decode, out)
  if not ok then
    return nil, "invalid JSON from deja: " .. tostring(decoded)
  end
  return decoded, nil
end

local function first_snippet(messages)
  if type(messages) ~= "table" then
    return ""
  end
  for _, m in ipairs(messages) do
    if type(m) == "table" and type(m.text) == "string" and vim.trim(m.text) ~= "" then
      return (m.text:gsub("%s+", " ")):sub(1, 180)
    end
  end
  return ""
end

local function normalize_session(raw, strict_flag)
  if type(raw) ~= "table" then
    return nil
  end
  local s = type(raw.session) == "table" and raw.session or raw
  if type(s.id) ~= "string" or s.id == "" then
    return nil
  end
  local snippet = s.snippet
  if (not snippet or snippet == "") and type(s.messages) == "table" then
    snippet = first_snippet(s.messages)
  end
  local updated = type(s.updated) == "string" and s.updated:sub(1, 16):gsub("T", " ") or ""
  return {
    id = s.id,
    short_id = s.id:sub(1, 8),
    harness = s.harness or "agent",
    project = s.project or "",
    path = s.path or "",
    title = (type(s.title) == "string" and vim.trim(s.title) ~= "") and vim.trim(s.title) or s.id:sub(1, 12),
    started = s.started or "",
    updated = updated,
    snippet = snippet or "",
    messages = type(s.messages) == "table" and s.messages or {},
    strict = strict_flag == true or raw.strict == true,
  }
end

function M.parse_search(decoded)
  local items = {}
  if type(decoded) ~= "table" then
    return items
  end
  local hits = vim.islist(decoded) and decoded or decoded.hits or decoded.sessions or {}
  for _, h in ipairs(hits) do
    local item = normalize_session(h, h.strict)
    if item then
      table.insert(items, item)
    end
  end
  return items
end

function M.parse_last(decoded)
  local items = {}
  if type(decoded) ~= "table" then
    return items
  end
  local list = vim.islist(decoded) and decoded or decoded.sessions or decoded.hits or {}
  for _, s in ipairs(list) do
    local item = normalize_session(s, false)
    if item then
      table.insert(items, item)
    end
  end
  return items
end

function M.parse_blame(decoded)
  local items = {}
  if type(decoded) ~= "table" then
    return items
  end
  local list = vim.islist(decoded) and decoded or decoded.hits or decoded.sessions or {}
  for _, entry in ipairs(list) do
    local item = normalize_session(entry, true)
    if item then
      table.insert(items, item)
    end
  end
  return items
end

function M.format_item(item)
  local proj = item.project ~= "" and (" · " .. item.project) or ""
  local ts = item.updated ~= "" and (" [" .. item.updated .. "]") or ""
  local summary = item.snippet ~= "" and item.snippet or item.title
  return string.format("[%s] %s%s%s — %s", item.harness, item.short_id, proj, ts, summary)
end

function M.format_session_markdown(envelope)
  local s = type(envelope) == "table" and (envelope.session or envelope) or {}
  local lines = {
    string.format("# %s", (type(s.title) == "string" and s.title ~= "") and s.title or (s.id or "Session")),
    "",
    string.format("- **Agent:** `%s`", s.harness or "unknown"),
    string.format("- **Session ID:** `%s`", s.id or "unknown"),
  }
  if s.project and s.project ~= "" then
    table.insert(lines, string.format("- **Project:** `%s`", s.project))
  end
  if s.updated and s.updated ~= "" then
    table.insert(lines, string.format("- **Updated:** `%s`", s.updated))
  end
  if type(envelope.touched) == "table" and #envelope.touched > 0 then
    table.insert(lines, string.format("- **Files touched (%d):** `%s`", #envelope.touched, table.concat(envelope.touched, "`, `")))
  end
  table.insert(lines, "")
  table.insert(lines, "---")
  local msgs = type(s.messages) == "table" and s.messages or {}
  for _, m in ipairs(msgs) do
    table.insert(lines, "")
    local hdr = string.format("### %s", (m.role or "message"):upper())
    if m.time and m.time ~= "" then
      hdr = hdr .. string.format(" (%s)", m.time:sub(1, 19):gsub("T", " "))
    end
    table.insert(lines, hdr)
    table.insert(lines, "")
    for _, l in ipairs(vim.split(tostring(m.text or ""), "\n", { plain = true })) do
      table.insert(lines, l)
    end
  end
  return lines
end

function M.open_float(lines, opts)
  opts = opts or {}
  local buf = vim.api.nvim_create_buf(false, true)
  vim.bo[buf].buftype = "nofile"
  vim.bo[buf].bufhidden = "wipe"
  vim.bo[buf].swapfile = false
  vim.bo[buf].filetype = opts.filetype or "markdown"
  vim.api.nvim_buf_set_lines(buf, 0, -1, false, lines)
  vim.bo[buf].modifiable = false

  local max_w = math.max(1, vim.o.columns - 2)
  local max_h = math.max(1, vim.o.lines - 2)
  local width = math.min(max_w, math.min(120, math.max(math.min(60, max_w), math.floor(vim.o.columns * 0.82))))
  local height = math.min(max_h, math.min(40, math.max(math.min(14, max_h), math.floor(vim.o.lines * 0.78))))
  local win = vim.api.nvim_open_win(buf, true, {
    relative = "editor",
    width = width,
    height = height,
    row = math.max(0, math.floor((vim.o.lines - height) / 2)),
    col = math.max(0, math.floor((vim.o.columns - width) / 2)),
    style = "minimal",
    border = "rounded",
    title = opts.title and (" " .. opts.title .. " ") or " deja-vu ",
    title_pos = "center",
  })
  vim.wo[win].wrap = true
  vim.wo[win].linebreak = true
  vim.wo[win].cursorline = true

  local close = function()
    if vim.api.nvim_win_is_valid(win) then
      vim.api.nvim_win_close(win, true)
    end
  end
  vim.keymap.set("n", "q", close, { buffer = buf, nowait = true, silent = true })
  vim.keymap.set("n", "<Esc>", close, { buffer = buf, nowait = true, silent = true })
  if opts.session_id then
    vim.keymap.set("n", "y", function()
      vim.fn.setreg("+", opts.session_id)
      vim.notify("deja: copied session ID " .. opts.session_id, vim.log.levels.INFO)
    end, { buffer = buf, nowait = true, silent = true, desc = "Copy session ID" })
    vim.keymap.set("n", "H", function()
      close()
      M.handoff(opts.session_id)
    end, { buffer = buf, nowait = true, silent = true, desc = "Open handoff digest" })
    vim.keymap.set("n", "R", function()
      close()
      M.resume(opts.session_id, opts.harness)
    end, { buffer = buf, nowait = true, silent = true, desc = "Resume session in terminal" })
  end
  return buf, win
end

function M.show(id, harness)
  if not id or vim.trim(id) == "" then
    vim.notify("deja: session ID required", vim.log.levels.WARN)
    return
  end
  local args = { "show", vim.trim(id), "--json", "--limit", "200" }
  if harness and harness ~= "" then
    vim.list_extend(args, { "--harness", harness })
  end
  local decoded, err = M.run_json(args)
  if not decoded then
    vim.notify("deja show: " .. err, vim.log.levels.ERROR)
    return
  end
  local lines = M.format_session_markdown(decoded)
  local s = decoded.session or decoded
  M.open_float(lines, {
    title = string.format("deja · %s · %s (%s: quit q · yank id y · handoff H · resume R)", s.harness or "session", tostring(s.id or id):sub(1, 8), s.project or "local"),
    session_id = s.id or id,
    harness = s.harness or harness,
  })
end

local function parse_shell_cd_line(line)
  local rest_after_cd = line:match("^cd%s+(.+)$")
  if not rest_after_cd then
    return nil, nil
  end
  local buf = {}
  local i = 1
  local n = #rest_after_cd
  local closed = true
  while i <= n do
    local ch = rest_after_cd:sub(i, i)
    if ch:match("%s") then
      break
    elseif ch == "'" then
      closed = false
      i = i + 1
      while i <= n do
        local c = rest_after_cd:sub(i, i)
        if c == "'" then
          closed = true
          i = i + 1
          break
        end
        table.insert(buf, c)
        i = i + 1
      end
      if not closed then
        return nil, nil
      end
    elseif ch == '"' then
      closed = false
      i = i + 1
      while i <= n do
        local c = rest_after_cd:sub(i, i)
        if c == "\\" and i < n then
          table.insert(buf, rest_after_cd:sub(i + 1, i + 1))
          i = i + 2
        elseif c == '"' then
          closed = true
          i = i + 1
          break
        else
          table.insert(buf, c)
          i = i + 1
        end
      end
      if not closed then
        return nil, nil
      end
    elseif ch == "\\" and i < n then
      table.insert(buf, rest_after_cd:sub(i + 1, i + 1))
      i = i + 2
    else
      table.insert(buf, ch)
      i = i + 1
    end
  end
  if #buf == 0 or i > n then
    return nil, nil
  end
  local cmd = rest_after_cd:sub(i):match("^%s*&&%s*(.+)$")
  if cmd then
    return table.concat(buf), vim.trim(cmd)
  end
  return nil, nil
end

local ps_curly_single_quotes = {
  "\226\128\152", -- U+2018
  "\226\128\153", -- U+2019
  "\226\128\154", -- U+201A
  "\226\128\155", -- U+201B
}

local function parse_powershell_resume_line(line)
  local inner = line:match('^powershell%.exe%s+%-NoProfile%s+%-Command%s+"Set%-Location%s+%-LiteralPath%s+(.+)"$')
  if not inner or inner:sub(1, 1) ~= "'" then
    return nil, nil
  end
  local buf = {}
  local i = 2
  local n = #inner
  while i <= n do
    if inner:sub(i, i + 1) == "''" then
      table.insert(buf, "'")
      i = i + 2
    elseif inner:sub(i, i) == "'" then
      local cmd = inner:sub(i + 1):match("^%s+%-ErrorAction%s+Stop;%s*(.+)$")
      if cmd then
        local dir = table.concat(buf)
        for _, q in ipairs(ps_curly_single_quotes) do
          dir = dir:gsub(q .. q, q)
        end
        return dir, vim.trim(cmd)
      end
      return nil, nil
    else
      table.insert(buf, inner:sub(i, i))
      i = i + 1
    end
  end
  return nil, nil
end

function M.parse_resume_output(out)
  if type(out) ~= "string" then
    return nil, nil
  end
  local cmd_line = nil
  local cwd = nil
  for _, raw_line in ipairs(vim.split(out, "\n", { plain = true })) do
    local line = vim.trim(raw_line)
    if line ~= "" and not line:match("^#") then
      local dir_part, rest = parse_shell_cd_line(line)
      if not dir_part then
        dir_part, rest = parse_powershell_resume_line(line)
      end
      if dir_part and rest and rest ~= "" then
        return rest, dir_part
      end
      cmd_line = line
    end
  end
  return cmd_line, cwd
end

function M.resume(id, harness)
  if not id or vim.trim(id) == "" then
    vim.notify("deja: session ID required", vim.log.levels.WARN)
    return
  end
  local target = vim.trim(id)
  local h = harness and vim.trim(harness) or ""
  local prefix = h .. ":"
  if h ~= "" and target:sub(1, #prefix) ~= prefix then
    target = prefix .. target
  end
  local out, err = M.run({ "resume", target })
  if not out then
    vim.notify("deja resume: " .. err, vim.log.levels.ERROR)
    return
  end
  local cmd_line, cwd = M.parse_resume_output(out)
  if not cmd_line then
    vim.notify("deja resume: nothing to run", vim.log.levels.WARN)
    return
  end
  vim.cmd("botright split")
  vim.fn.termopen(cmd_line, { cwd = cwd })
  vim.cmd("startinsert")
end

local function pick_items(items, title, on_choice)
  local choose = on_choice or function(it)
    M.show(it.id, it.harness)
  end
  if #items == 0 then
    vim.notify("deja: no matching sessions", vim.log.levels.INFO)
    return
  end
  local backend = M.config.picker or "auto"

  if (backend == "auto" or backend == "snacks") and package.loaded["snacks"] and _G.Snacks and _G.Snacks.picker then
    local snack_items = {}
    for idx, it in ipairs(items) do
      local preview_lines = {
        string.format("# [%s] %s", it.harness, it.title),
        "",
        string.format("- **ID:** `%s`", it.id),
        string.format("- **Project:** `%s`", it.project),
        string.format("- **Updated:** `%s`", it.updated),
        "",
      }
      if #it.messages > 0 then
        for _, m in ipairs(it.messages) do
          table.insert(preview_lines, string.format("### %s", (m.role or "turn"):upper()))
          table.insert(preview_lines, tostring(m.text or ""))
          table.insert(preview_lines, "")
        end
      elseif it.snippet ~= "" then
        table.insert(preview_lines, it.snippet)
      end
      table.insert(snack_items, {
        idx = idx,
        text = M.format_item(it),
        item = it,
        preview = { text = table.concat(preview_lines, "\n"), ft = "markdown" },
      })
    end
    _G.Snacks.picker.pick({
      title = title,
      items = snack_items,
      format = "text",
      preview = "preview",
      confirm = function(picker, selected)
        picker:close()
        if selected and selected.item then
          choose(selected.item)
        end
      end,
    })
    return
  end

  if backend == "auto" or backend == "telescope" then
    local ok_pickers, pickers = pcall(require, "telescope.pickers")
    local ok_finders, finders = pcall(require, "telescope.finders")
    local ok_conf, conf_mod = pcall(require, "telescope.config")
    local ok_actions, actions = pcall(require, "telescope.actions")
    local ok_state, action_state = pcall(require, "telescope.actions.state")
    local ok_prev, previewers = pcall(require, "telescope.previewers")
    if ok_pickers and ok_finders and ok_conf and ok_actions and ok_state and ok_prev then
      pickers.new({}, {
        prompt_title = title,
        finder = finders.new_table({
          results = items,
          entry_maker = function(it)
            local display = M.format_item(it)
            return {
              value = it,
              display = display,
              ordinal = display .. " " .. it.id,
            }
          end,
        }),
        sorter = conf_mod.values.generic_sorter({}),
        previewer = previewers.new_buffer_previewer({
          title = "Session Preview",
          define_preview = function(self, entry)
            local it = entry.value
            vim.bo[self.state.bufnr].filetype = "markdown"
            local out, _ = M.run_json({ "show", it.id, "--json", "--limit", "40", "--harness", it.harness })
            local lines = out and M.format_session_markdown(out) or { it.title, "", it.snippet }
            vim.api.nvim_buf_set_lines(self.state.bufnr, 0, -1, false, lines)
          end,
        }),
        attach_mappings = function(prompt_bufnr)
          actions.select_default:replace(function()
            actions.close(prompt_bufnr)
            local sel = action_state.get_selected_entry()
            if sel and sel.value then
              choose(sel.value)
            end
          end)
          return true
        end,
      }):find()
      return
    end
  end

  if backend == "auto" or backend == "fzf" then
    local ok_fzf, fzf = pcall(require, "fzf-lua")
    if ok_fzf then
      local map = {}
      local labels = {}
      for _, it in ipairs(items) do
        local lbl = M.format_item(it)
        map[lbl] = it
        table.insert(labels, lbl)
      end
      fzf.fzf_exec(labels, {
        prompt = title .. "> ",
        actions = {
          ["default"] = function(selected)
            if selected and selected[1] and map[selected[1]] then
              choose(map[selected[1]])
            end
          end,
        },
      })
      return
    end
  end

  vim.ui.select(items, {
    prompt = title,
    format_item = M.format_item,
  }, function(choice)
    if choice then
      choose(choice)
    end
  end)
end

function M.pick(opts)
  opts = opts or {}
  local on_choice = opts.on_choice
  local q = opts.query and vim.trim(opts.query) or ""
  if q == "" then
    local count = tostring(tonumber(opts.limit) or M.config.limit or 40)
    local decoded, err = M.run_json({ "last", count, "--json" })
    if not decoded then
      vim.notify("deja last: " .. err, vim.log.levels.ERROR)
      return
    end
    pick_items(M.parse_last(decoded), opts.title or "deja recent sessions", on_choice)
    return
  end
  local args = { "search", "--json", "--limit", tostring(tonumber(opts.limit) or M.config.limit or 40) }
  if M.config.project_scoped then
    local cwd_name = vim.fn.fnamemodify(vim.fn.getcwd(), ":t")
    if cwd_name ~= "" then
      vim.list_extend(args, { "--project", cwd_name })
    end
  end
  vim.list_extend(args, { "--", q })
  local decoded, err = M.run_json(args)
  if not decoded then
    vim.notify("deja search: " .. err, vim.log.levels.ERROR)
    return
  end
  pick_items(M.parse_search(decoded), opts.title or ("deja recall: " .. q), on_choice)
end

function M.recall(query)
  local run_search = function(q)
    if not q or vim.trim(q) == "" then
      M.last()
      return
    end
    local args = { "search", "--json", "--limit", tostring(M.config.limit or 40) }
    if M.config.project_scoped then
      local cwd_name = vim.fn.fnamemodify(vim.fn.getcwd(), ":t")
      if cwd_name ~= "" then
        vim.list_extend(args, { "--project", cwd_name })
      end
    end
    vim.list_extend(args, { "--", vim.trim(q) })
    local decoded, err = M.run_json(args)
    if not decoded then
      vim.notify("deja search: " .. err, vim.log.levels.ERROR)
      return
    end
    pick_items(M.parse_search(decoded), "deja recall: " .. vim.trim(q))
  end

  if query and vim.trim(query) ~= "" then
    run_search(query)
    return
  end
  vim.ui.input({ prompt = "deja recall (blank for recent): " }, function(input)
    if input == nil then
      return
    end
    run_search(input)
  end)
end

function M.last(n)
  local count = tostring(tonumber(n) or M.config.limit or 40)
  local decoded, err = M.run_json({ "last", count, "--json" })
  if not decoded then
    vim.notify("deja last: " .. err, vim.log.levels.ERROR)
    return
  end
  pick_items(M.parse_last(decoded), "deja recent sessions")
end

function M.blame(opts)
  opts = opts or {}
  local file = vim.api.nvim_buf_get_name(0)
  if file == "" then
    vim.notify("deja blame: current buffer has no file path", vim.log.levels.WARN)
    return
  end
  local rel = vim.fn.fnamemodify(file, ":.")
  local target = opts.file_only and rel or string.format("%s:%d", rel, vim.api.nvim_win_get_cursor(0)[1])
  local decoded, err = M.run_json({ "blame", "--json", "--", target }, { cwd = vim.fn.getcwd() })
  if not decoded then
    vim.notify("deja blame: " .. err, vim.log.levels.ERROR)
    return
  end
  local items = M.parse_blame(decoded)
  if #items == 0 and not opts.file_only then
    decoded, err = M.run_json({ "blame", "--json", "--", rel }, { cwd = vim.fn.getcwd() })
    if decoded then
      items = M.parse_blame(decoded)
      target = rel
    end
  end
  if #items == 1 then
    M.show(items[1].id, items[1].harness)
    return
  end
  pick_items(items, "deja blame " .. target)
end

function M.handoff(id_or_agent)
  local args = { "handoff" }
  if id_or_agent and vim.trim(id_or_agent) ~= "" then
    table.insert(args, vim.trim(id_or_agent))
  end
  local out, err = M.run(args, { cwd = vim.fn.getcwd() })
  if not out then
    vim.notify("deja handoff: " .. err, vim.log.levels.ERROR)
    return
  end
  vim.fn.setreg("+", out)
  local lines = vim.split(out, "\n", { plain = true })
  M.open_float(lines, {
    title = "deja handoff (copied to + clipboard · press q to close)",
  })
end

function M.fix(err_query)
  local run_fix = function(q)
    if not q or vim.trim(q) == "" then
      return
    end
    local out, err = M.run({ "fix", "--", vim.trim(q) }, { cwd = vim.fn.getcwd() })
    if not out then
      vim.notify("deja fix: " .. err, vim.log.levels.ERROR)
      return
    end
    M.open_float(vim.split(out, "\n", { plain = true }), {
      title = "deja fix: " .. vim.trim(q),
    })
  end

  if err_query and vim.trim(err_query) ~= "" then
    run_fix(err_query)
    return
  end
  local diags = vim.diagnostic.get(0, { lnum = vim.api.nvim_win_get_cursor(0)[1] - 1 })
  local default_msg = (#diags > 0 and diags[1].message) and diags[1].message:gsub("%s+", " ") or ""
  vim.ui.input({ prompt = "deja fix error: ", default = default_msg }, function(input)
    if input then
      run_fix(input)
    end
  end)
end

function M.statusline(opts)
  opts = opts or {}
  local bin = M.resolve_bin()
  if not bin then
    return ""
  end
  local cwd = opts.cwd or vim.fn.getcwd()
  local ttl_ms = opts.ttl_ms or M.config.statusline_ttl_ms or 5000
  local now = now_ms()
  local entry = statusline_cache[cwd]
  if entry and now < entry.expires_at then
    return entry.text
  end

  if not entry then
    entry = { text = "", expires_at = 0, in_flight = false }
    statusline_cache[cwd] = entry
  end

  if not entry.in_flight then
    entry.in_flight = true
    local finish = function(code, stdout)
      vim.schedule(function()
        local cur = statusline_cache[cwd]
        if not cur then
          return
        end
        cur.in_flight = false
        cur.expires_at = now_ms() + ttl_ms
        local next_text = ""
        if code == 0 and stdout then
          next_text = vim.trim((stdout:gsub("\n.*", "")))
        end
        local changed = cur.text ~= next_text
        cur.text = next_text
        if changed then
          pcall(vim.cmd.redrawstatus)
        end
      end)
    end

    if vim.system then
      vim.system({ bin, "statusline" }, { text = true, cwd = cwd }, function(res)
        finish(res.code, res.stdout)
      end)
    else
      local stdout_chunks = {}
      vim.fn.jobstart({ bin, "statusline" }, {
        cwd = cwd,
        stdout_buffered = true,
        on_stdout = function(_, data)
          if type(data) == "table" then
            table.insert(stdout_chunks, table.concat(data, "\n"))
          end
        end,
        on_exit = function(_, code)
          finish(code, table.concat(stdout_chunks, "\n"))
        end,
      })
    end
  end

  return entry.text
end

function M.setup(opts)
  M.config = vim.tbl_deep_extend("force", M.config, opts or {})
  if M.config.keymaps then
    local map = type(M.config.keymaps) == "table" and M.config.keymaps or {}
    vim.keymap.set("n", map.recall or "<leader>dr", function() M.recall() end, { desc = "Deja: Recall agent sessions" })
    vim.keymap.set("n", map.last or "<leader>dl", function() M.last() end, { desc = "Deja: Recent agent sessions" })
    vim.keymap.set("n", map.blame or "<leader>db", function() M.blame() end, { desc = "Deja: Blame line across AI sessions" })
    vim.keymap.set("n", map.handoff or "<leader>dh", function() M.handoff() end, { desc = "Deja: Copy & view handoff digest" })
    vim.keymap.set("n", map.fix or "<leader>df", function() M.fix() end, { desc = "Deja: Recall past fix for diagnostic" })
  end
  return M
end

return M
