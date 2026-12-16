CREATE TABLE projects (
    id TEXT PRIMARY KEY,
    git_repo_path TEXT
);

CREATE TABLE tasks (
    id TEXT PRIMARY KEY,
    title TEXT,
    project_id TEXT
);

CREATE TABLE chats (
    id TEXT PRIMARY KEY,
    task_id TEXT,
    chat_role TEXT,
    container_ref TEXT,
    created_at TEXT
);

CREATE TABLE execution_processes (
    id TEXT PRIMARY KEY,
    chat_id TEXT,
    run_reason TEXT,
    executor_action TEXT,
    created_at TEXT,
    completed_at TEXT,
    status TEXT
);

CREATE TABLE execution_process_normalized_logs (
    execution_id TEXT,
    logs TEXT
);

CREATE TABLE executor_sessions (
    id TEXT PRIMARY KEY,
    execution_process_id TEXT,
    session_id TEXT
);

INSERT INTO projects (id, git_repo_path) VALUES
    ('proj-1', '/Users/alex/work/zenflow-demo');

INSERT INTO tasks (id, title, project_id) VALUES
    ('task-1', 'Fix WAL checkpoint stall', 'proj-1');

INSERT INTO chats (id, task_id, chat_role, container_ref, created_at) VALUES
    ('chat-main-01', 'task-1', 'main', '/Users/alex/work/zenflow-demo/.worktrees/t1', '2026-09-15T10:00:00Z'),
    ('chat-rev-01', 'task-1', 'reviewer', '/Users/alex/work/zenflow-demo/.worktrees/t1', '2026-09-15T10:05:00Z');

INSERT INTO execution_processes (id, chat_id, run_reason, executor_action, created_at, completed_at, status) VALUES
    ('exec-setup', 'chat-main-01', 'setupscript', '{"typ":{"type":"ScriptRequest","script":"npm ci"}}', '2026-09-15T10:00:01Z', '2026-09-15T10:00:05Z', 'completed'),
    ('exec-01', 'chat-main-01', 'codingagent', '{"typ":{"type":"CodingAgentInitialRequest","prompt":"Check why the WAL checkpoint stalls on shutdown."}}', '2026-09-15T10:00:10Z', '2026-09-15T10:01:00Z', 'completed'),
    ('exec-02', 'chat-main-01', 'codingagent', '{"typ":{"type":"CodingAgentFollowUpRequest","prompt":"Add a regression test for the busy timeout."}}', '2026-09-15T10:02:00Z', '2026-09-15T10:02:45Z', 'completed'),
    ('exec-rev-01', 'chat-rev-01', 'codingagent', '{"typ":{"type":"CodingAgentInitialRequest","prompt":"Review the diff for race conditions."}}', '2026-09-15T10:05:01Z', '2026-09-15T10:05:30Z', 'completed');

INSERT INTO execution_process_normalized_logs (execution_id, logs) VALUES
('exec-01', '[{"op":"add","path":"/entries/0","value":{"type":"NORMALIZED_ENTRY","content":{"timestamp":"2026-09-15T10:00:12Z","entry_type":{"type":"thinking"},"content":"Drafting thought"}}}]
[{"op":"replace","path":"/entries/0","value":{"type":"NORMALIZED_ENTRY","content":{"timestamp":"2026-09-15T10:00:14Z","entry_type":{"type":"thinking"},"content":"Longer thinking delta that must be dropped"}}}]
[{"op":"add","path":"/entries/1","value":{"type":"NORMALIZED_ENTRY","content":{"timestamp":"2026-09-15T10:00:20Z","entry_type":{"type":"tool_use","tool_name":"read_file","action_type":{"action":"file_read","path":"/Users/alex/work/zenflow-demo/db.go"}},"content":"Read db.go"}}}]
[{"op":"add","path":"/entries/2","value":{"type":"NORMALIZED_ENTRY","content":{"timestamp":"2026-09-15T10:00:30Z","entry_type":{"type":"assistant_message"},"content":"Checking db.go..."}}}]
[{"op":"replace","path":"/entries/2","value":{"type":"NORMALIZED_ENTRY","content":{"timestamp":"2026-09-15T10:00:55Z","entry_type":{"type":"assistant_message"},"content":"The checkpoint call ran without PRAGMA busy_timeout, so a concurrent reader aborted it."}}}]'),
('exec-02', '[{"op":"add","path":"/entries/0","value":{"type":"NORMALIZED_ENTRY","content":{"timestamp":"2026-09-15T10:02:10Z","entry_type":{"type":"tool_use","tool_name":"edit_file","action_type":{"action":"file_edit","path":"/Users/alex/work/zenflow-demo/db_test.go"}},"content":"Edited db_test.go"}}}]
[{"op":"add","path":"/entries/1","value":{"type":"NORMALIZED_ENTRY","content":{"timestamp":"2026-09-15T10:02:25Z","entry_type":{"type":"tool_use","tool_name":"bash","action_type":{"action":"command_run","command":"go test ./..."}},"content":"Ran tests"}}}]
[{"op":"add","path":"/entries/2","value":{"type":"NORMALIZED_ENTRY","content":{"timestamp":"2026-09-15T10:02:40Z","entry_type":{"type":"assistant_message"},"content":"Added TestWALCheckpointBusyTimeout and verified go test ./... passes."}}}]'),
('exec-rev-01', '[{"op":"add","path":"/entries/0","value":{"type":"NORMALIZED_ENTRY","content":{"timestamp":"2026-09-15T10:05:25Z","entry_type":{"type":"assistant_message"},"content":"No race conditions found."}}}]');

INSERT INTO executor_sessions (id, execution_process_id, session_id) VALUES
    ('es-1', 'exec-01', 'zencoder-cli-01'),
    ('es-2', 'exec-02', 'zencoder-cli-01');
