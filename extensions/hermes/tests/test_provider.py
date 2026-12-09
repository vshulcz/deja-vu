"""Standard-library unittest suite (unit + real-binary E2E) for extensions/hermes/__init__.py."""

import importlib.util
import json
import os
import shutil
import subprocess
import sys
import tempfile
import types
import unittest
from datetime import datetime, timedelta, timezone
from pathlib import Path
from unittest import mock

HERMES_DIR = Path(__file__).resolve().parent.parent
REPO_ROOT = HERMES_DIR.parent.parent
HERMES_INIT = HERMES_DIR / "__init__.py"


def _load_hermes_module(include_recall_status=True, module_name="deja_hermes_provider_test"):
    """Load extensions/hermes/__init__.py with a stubbed agent.memory_provider module."""
    prev_agent = sys.modules.get("agent")
    prev_mp = sys.modules.get("agent.memory_provider")

    agent_mod = types.ModuleType("agent")
    mp_mod = types.ModuleType("agent.memory_provider")

    class MemoryProvider:
        pass

    mp_mod.MemoryProvider = MemoryProvider
    if include_recall_status:
        class RecallStatus:
            def __init__(self, provider_label="", count=0, **_kwargs):
                self.provider_label = provider_label
                self.count = count

        mp_mod.RecallStatus = RecallStatus

    agent_mod.memory_provider = mp_mod
    sys.modules["agent"] = agent_mod
    sys.modules["agent.memory_provider"] = mp_mod

    try:
        spec = importlib.util.spec_from_file_location(module_name, HERMES_INIT)
        mod = importlib.util.module_from_spec(spec)
        assert spec is not None and spec.loader is not None
        spec.loader.exec_module(mod)
        return mod
    finally:
        if prev_agent is None:
            sys.modules.pop("agent", None)
        else:
            sys.modules["agent"] = prev_agent
        if prev_mp is None:
            sys.modules.pop("agent.memory_provider", None)
        else:
            sys.modules["agent.memory_provider"] = prev_mp


class _FakeAgent:
    def __init__(self, suppress_status_output=False):
        self.suppress_status_output = suppress_status_output

    def _emit_status(self, *_args, **_kwargs):
        return None


class HermesHelperUnitTest(unittest.TestCase):
    def setUp(self):
        self.mod = _load_hermes_module()
        self.mod._HOOK_EXT = None

    def test_bounded_messages_truncates_content_and_keeps_newest_turns(self):
        original_long = {"role": "assistant", "content": "a" * 5000}
        msgs = [
            "not-a-dict",
            {"role": "user", "content": "oldest-" + ("x" * 200)},
            original_long,
            {"role": "user", "content": "newest"},
        ]

        # Generous limit: non-dict dropped, long content truncated without mutating caller.
        bounded = self.mod._bounded_messages(msgs, limit=100_000)
        self.assertEqual(len(bounded), 3)
        self.assertEqual(len(bounded[1]["content"]), 4000)
        self.assertEqual(len(original_long["content"]), 5000)
        self.assertEqual(bounded[-1]["content"], "newest")

        # Tight limit: only the newest turn fits.
        tight = self.mod._bounded_messages(msgs, limit=60)
        self.assertEqual(tight, [{"role": "user", "content": "newest"}])

        # Empty / None inputs return empty list.
        self.assertEqual(self.mod._bounded_messages(None), [])
        self.assertEqual(self.mod._bounded_messages([]), [])

    def test_recall_args_offset_clamping_and_dash_guard(self):
        self.assertEqual(self.mod._recall_args({"query": "worker.go"}), ["recall", "worker.go"])
        self.assertEqual(self.mod._recall_args({"query": "worker.go", "offset": 0}), ["recall", "worker.go"])
        self.assertEqual(self.mod._recall_args({"query": "worker.go", "offset": -5}), ["recall", "worker.go"])
        self.assertEqual(self.mod._recall_args({"query": "worker.go", "offset": "bad"}), ["recall", "worker.go"])
        self.assertEqual(
            self.mod._recall_args({"query": "worker.go", "offset": 15}),
            ["recall", "--offset", "15", "worker.go"],
        )
        self.assertEqual(
            self.mod._recall_args({"query": "worker.go", "offset": 10**12}),
            ["recall", "--offset", str(10**9), "worker.go"],
        )
        self.assertEqual(
            self.mod._recall_args({"query": "  --json  "}),
            ["recall", "--", "--json"],
        )
        self.assertEqual(
            self.mod._recall_args({"query": "-n", "offset": 7}),
            ["recall", "--offset", "7", "--", "-n"],
        )

    def test_split_reply_parses_json_envelope_and_plain_fallback(self):
        self.assertEqual(self.mod._split_reply(""), ("", ""))
        self.assertEqual(self.mod._split_reply("   \n  "), ("", ""))
        self.assertEqual(self.mod._split_reply("plain recall text\n"), ("plain recall text", ""))

        envelope = json.dumps({
            "hookSpecificOutput": {"additionalContext": "  - fix race  \n"},
            "systemMessage": "  deja: from claude  ",
        })
        self.assertEqual(
            self.mod._split_reply("noise line\n" + envelope + "\n"),
            ("- fix race", "deja: from claude"),
        )

        # JSON object without expected keys falls back to plain text.
        unrelated = json.dumps({"other": 1})
        self.assertEqual(self.mod._split_reply(unrelated), (unrelated, ""))

        # Message-only envelope returns empty context and extracted note.
        note_only = json.dumps({"systemMessage": "deja: indexing"})
        self.assertEqual(self.mod._split_reply(note_only), ("", "deja: indexing"))

    def test_indicator_label_formats_zero_single_and_multiline_notes(self):
        self.assertEqual(self.mod._indicator_label([]), "deja")
        self.assertEqual(self.mod._indicator_label(["   \n  "]), "deja")
        self.assertEqual(
            self.mod._indicator_label(["deja: recalled via: claude"]),
            "deja · recalled via claude",
        )
        self.assertEqual(
            self.mod._indicator_label(["Deja-Vu — line one\ndeja: line two"]),
            "deja · line one\n   line two\n  ",
        )

    def test_status_prints_and_cwd_resolution(self):
        agent_show = _FakeAgent(suppress_status_output=False)
        agent_quiet = _FakeAgent(suppress_status_output=True)
        self.assertTrue(self.mod._status_prints(agent_show._emit_status))
        self.assertFalse(self.mod._status_prints(agent_quiet._emit_status))

        with mock.patch.object(sys.stdout, "isatty", return_value=True):
            self.assertTrue(self.mod._status_prints(None))
        with mock.patch.object(sys.stdout, "isatty", return_value=False):
            self.assertFalse(self.mod._status_prints(None))

        with tempfile.TemporaryDirectory() as tmp:
            self.assertEqual(self.mod._cwd(cwd=tmp), tmp)
            self.assertEqual(self.mod._cwd(cwd="/nonexistent-deja-path-xyz", workspace=tmp), tmp)

    def test_windows_no_window_flag_and_hook_ext_state_transitions(self):
        # On POSIX, _NO_WINDOW is 0.
        if os.name != "nt":
            self.assertEqual(self.mod._NO_WINDOW, 0)

        # Simulate Windows import environment to verify _NO_WINDOW picks up CREATE_NO_WINDOW.
        fake_flag = 0x08000000
        with mock.patch.object(os, "name", "nt"), mock.patch.object(
            subprocess, "CREATE_NO_WINDOW", fake_flag, create=True
        ):
            win_mod = _load_hermes_module(module_name="deja_hermes_win_test")
            self.assertEqual(win_mod._NO_WINDOW, fake_flag)

            captured = {}

            def fake_subproc_run(cmd, **kwargs):
                captured["cmd"] = cmd
                captured["kwargs"] = kwargs
                return subprocess.CompletedProcess(cmd, 0, '{"ok": true}\n', "")

            with mock.patch.object(win_mod.subprocess, "run", side_effect=fake_subproc_run):
                win_mod._HOOK_EXT = None
                res = win_mod._deja_ext("context", {"cwd": "."})
            self.assertEqual(res, {"ok": True})
            self.assertTrue(win_mod._HOOK_EXT)
            self.assertEqual(captured["kwargs"]["creationflags"], fake_flag)

        # Timeout does not latch _HOOK_EXT to False; non-JSON/error does latch False.
        self.mod._HOOK_EXT = None
        with mock.patch.object(
            self.mod, "_run_deja", side_effect=subprocess.TimeoutExpired(["deja"], 5)
        ):
            self.assertIsNone(self.mod._deja_ext("prompt", {"prompt": "hi"}))
            self.assertIsNone(self.mod._HOOK_EXT)

        with mock.patch.object(
            self.mod,
            "_run_deja",
            return_value=subprocess.CompletedProcess(["deja"], 2, "not-json", "unknown command"),
        ) as mock_run:
            self.assertIsNone(self.mod._deja_ext("prompt", {"prompt": "hi"}))
            self.assertFalse(self.mod._HOOK_EXT)
            # Subsequent call short-circuits without invoking _run_deja again.
            self.assertIsNone(self.mod._deja_ext("prompt", {"prompt": "hi"}))
            self.assertEqual(mock_run.call_count, 1)

    def test_hermes_017_without_recall_status_loads_and_disables_status(self):
        legacy_mod = _load_hermes_module(
            include_recall_status=False, module_name="deja_hermes_no_status_test"
        )
        self.assertIsNone(legacy_mod.RecallStatus)
        prov = legacy_mod.DejaMemoryProvider()
        prov._last_text = "- something recalled"
        prov._last_count = 1
        self.assertIsNone(prov.recall_status())


class HermesDegradationUnitTest(unittest.TestCase):
    def setUp(self):
        self.mod = _load_hermes_module()
        self.mod._HOOK_EXT = None
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.workspace = Path(self.tmp.name) / "work"
        self.workspace.mkdir(parents=True, exist_ok=True)

    def test_missing_binary_degrades_gracefully_across_lifecycle(self):
        self.mod.DEJA = os.path.join(self.tmp.name, "missing-deja-binary")
        prov = self.mod.DejaMemoryProvider()
        self.assertFalse(prov.is_available())
        self.assertIn("brew install deja-vu", prov.unavailable_reason())

        prov.initialize("s-missing", platform="cli", cwd=str(self.workspace))
        self.assertEqual(prov.prefetch("worker.go"), "")
        self.assertIsNone(prov.recall_status())
        self.assertEqual(prov.on_pre_compress([{"role": "user", "content": "msg"}]), "")
        prov.on_session_switch("s-missing-2", reason="compression", cwd=str(self.workspace))
        prov.on_memory_write("add", "memory", "- remember this")
        prov.on_session_end([])

        for tool, args in (
            ("deja_recall", {"query": "worker.go"}),
            ("deja_fix", {"error": "boom"}),
            ("deja_blame", {"path": "worker.go"}),
        ):
            payload = json.loads(prov.handle_tool_call(tool, args))
            self.assertIn("nothing in this machine's history matches", payload["result"])

        unknown = json.loads(prov.handle_tool_call("deja_nope", {}))
        self.assertIn("unknown tool", unknown["error"])

    def test_timeout_and_nonzero_exit_never_raise(self):
        prov = self.mod.DejaMemoryProvider()
        prov.initialize("s-err", platform="cli", cwd=str(self.workspace))

        # Timeout on every call returns empty / fallback without raising.
        with mock.patch.object(
            self.mod, "_run_deja", side_effect=subprocess.TimeoutExpired(["deja"], 5)
        ):
            self.assertEqual(prov.prefetch("some query"), "")
            self.assertIsNone(prov.recall_status())
            recall = json.loads(prov.handle_tool_call("deja_recall", {"query": "some query"}))
            self.assertIn("nothing in this machine's history matches", recall["result"])

        # Non-zero exit with ok=False envelope surfaces tool error cleanly and empty prefetch.
        self.mod._HOOK_EXT = None
        prov.initialize("s-fail", platform="cli", cwd=str(self.workspace))
        err_envelope = json.dumps({"ok": False, "error": "index locked"}) + "\n"
        with mock.patch.object(
            self.mod,
            "_run_deja",
            return_value=subprocess.CompletedProcess(["deja"], 1, err_envelope, "err"),
        ):
            self.assertEqual(prov.prefetch("some query"), "")
            for tool, args in (
                ("deja_recall", {"query": "q"}),
                ("deja_fix", {"error": "e"}),
                ("deja_blame", {"path": "p"}),
            ):
                res = json.loads(prov.handle_tool_call(tool, args))
                self.assertEqual(res, {"error": "index locked"})

        # Non-zero exit with plain stderr/empty stdout falls back gracefully.
        self.mod._HOOK_EXT = None
        prov.initialize("s-nz", platform="cli", cwd=str(self.workspace))
        with mock.patch.object(
            self.mod,
            "_run_deja",
            return_value=subprocess.CompletedProcess(["deja"], 2, "", "fatal failure"),
        ):
            self.assertEqual(prov.prefetch("some query"), "")
            paged = json.loads(prov.handle_tool_call("deja_recall", {"query": "q", "offset": 5}))
            self.assertIn("cannot page recall", paged["result"])

    def test_cron_skips_prefetch_and_note_holding_fallback(self):
        prov = self.mod.DejaMemoryProvider()
        prov.initialize("cron-1", platform="cron", cwd=str(self.workspace))
        with mock.patch.object(self.mod, "_run_deja") as mock_run:
            self.assertEqual(prov.prefetch("anything"), "")
            mock_run.assert_not_called()

        # Verify fallback note holding when settle is unavailable: progress lines are not held,
        # normal notes wait until a turn produces recalled text.
        self.mod._HOOK_EXT = False
        agent = _FakeAgent(suppress_status_output=False)
        prov.initialize("cli-hold", platform="cli", status_callback=agent._emit_status, cwd=str(self.workspace))

        turn1_reply = json.dumps({
            "hookSpecificOutput": {"additionalContext": ""},
            "systemMessage": "deja: indexing your history — recall comes online\ndeja: 1 note ready",
        })
        turn2_reply = json.dumps({
            "hookSpecificOutput": {"additionalContext": "- kept decision"},
            "systemMessage": "",
        })
        replies = iter([turn1_reply, "", turn2_reply])

        def fake_deja(args, payload="", timeout=10, cwd=None):
            return next(replies, "")

        with mock.patch.object(self.mod, "_deja", side_effect=fake_deja):
            self.assertEqual(prov.prefetch("turn 1"), "")
            self.assertIsNone(prov.recall_status())
            self.assertEqual(prov._held_notes, ["deja: 1 note ready"])

            self.assertEqual(prov.prefetch("turn 2"), "- kept decision")
            status = prov.recall_status()
            self.assertIsNotNone(status)
            self.assertEqual(status.count, 1)
            self.assertEqual(status.provider_label, "deja · 1 note ready")
            self.assertEqual(prov._held_notes, [])


class DejaMemoryProviderLiveE2ETest(unittest.TestCase):
    _build_tmp = None
    _deja_bin = ""

    @classmethod
    def setUpClass(cls):
        explicit = os.environ.get("DEJA_BIN", "").strip()
        if explicit:
            if not os.path.isfile(explicit):
                raise RuntimeError(f"DEJA_BIN does not exist: {explicit}")
            cls._deja_bin = explicit
            return

        go_bin = shutil.which("go")
        if not go_bin:
            raise unittest.SkipTest("neither DEJA_BIN nor go is available for live E2E tests")

        cls._build_tmp = tempfile.TemporaryDirectory()
        bin_name = "deja.exe" if os.name == "nt" else "deja"
        out_bin = Path(cls._build_tmp.name) / bin_name
        built = subprocess.run(
            [go_bin, "build", "-o", str(out_bin), "./cmd/deja"],
            cwd=str(REPO_ROOT),
            capture_output=True,
            text=True,
            check=False,
        )
        if built.returncode != 0:
            cls._build_tmp.cleanup()
            cls._build_tmp = None
            raise RuntimeError(f"go build ./cmd/deja failed:\n{built.stderr}\n{built.stdout}")
        cls._deja_bin = str(out_bin)

    @classmethod
    def tearDownClass(cls):
        if cls._build_tmp is not None:
            cls._build_tmp.cleanup()
            cls._build_tmp = None

    def setUp(self):
        self.mod = _load_hermes_module()
        self.mod.DEJA = self._deja_bin
        self.mod._HOOK_EXT = None

        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.base = Path(self.tmp.name).resolve()

        self.home = self.base / "home"
        self.xdg_data = self.base / "xdg-data"
        self.xdg_config = self.base / "xdg-config"
        self.xdg_cache = self.base / "xdg-cache"
        self.deja_data = self.base / "deja-data"
        self.workspace = self.base / "work" / "hermes-app"
        self.claude_projects = self.home / ".claude" / "projects" / "hermes-app"

        for d in (
            self.home,
            self.xdg_data,
            self.xdg_config,
            self.xdg_cache,
            self.deja_data,
            self.workspace,
            self.claude_projects,
            self.home / "AppData" / "Roaming",
            self.home / "AppData" / "Local",
        ):
            d.mkdir(parents=True, exist_ok=True)

        self.worker_file = self.workspace / "scheduler.go"
        self.worker_file.write_text("package app\n", encoding="utf-8")
        self._seed_synthetic_sessions()

        self.env_overrides = {
            "HOME": str(self.home),
            "USERPROFILE": str(self.home),
            "APPDATA": str(self.home / "AppData" / "Roaming"),
            "LOCALAPPDATA": str(self.home / "AppData" / "Local"),
            "XDG_DATA_HOME": str(self.xdg_data),
            "XDG_CONFIG_HOME": str(self.xdg_config),
            "XDG_CACHE_HOME": str(self.xdg_cache),
            "DEJA_DATA_DIR": str(self.deja_data),
            "DEJA_INDEX_DIR": str(self.deja_data / "index.db"),
            "DEJA_NOTES_FILE": str(self.deja_data / "notes.jsonl"),
            "DEJA_WARMUP_SENTINEL": str(self.deja_data / "warmup-guard"),
            "DEJA_POLICY_FILE": str(self.deja_data / "missing-policy.json"),
            "DEJA_CLAUDE_ROOT": str(self.claude_projects.parent),
            "DEJA_CODEX_ROOT": str(self.base / "codex"),
            "DEJA_OPENCODE_DB": str(self.base / "opencode.db"),
            "DEJA_HERMES_HOME": str(self.base / "hermes-home"),
            "HERMES_HOME": str(self.base / "hermes-home"),
            "CLAUDE_PROJECT_DIR": "",
            "CLAUDE_CONFIG_DIR": "",
            "DEJA_HOOK_REFRESH": "1",
            "DEJA_EMBED_OFF": "1",
            "DEJA_NO_AUTO_INDEX": "",
            "NO_COLOR": "1",
        }

    def _seed_synthetic_sessions(self):
        now = datetime.now(timezone.utc)

        def write_error_fix_session(sid, offset_min):
            def ts(delta):
                return (now - timedelta(minutes=offset_min - delta)).strftime("%Y-%m-%dT%H:%M:%SZ")

            def entry(role, content, delta):
                return json.dumps({
                    "type": role,
                    "sessionId": sid,
                    "cwd": str(self.workspace),
                    "timestamp": ts(delta),
                    "message": {"role": role, "content": content},
                })

            lines = [
                entry("user", "fix failing scheduler check", 0),
                entry(
                    "assistant",
                    [{"type": "tool_use", "id": "u1", "name": "Bash", "input": {"command": "hermescheck_7419 ./..."}}],
                    1,
                ),
                entry(
                    "user",
                    [{
                        "type": "tool_result",
                        "tool_use_id": "u1",
                        "is_error": True,
                        "content": "zsh:1: command not found: hermescheck_7419",
                    }],
                    2,
                ),
                entry(
                    "assistant",
                    [{"type": "tool_use", "id": "u2", "name": "Bash", "input": {"command": "brew install hermescheck_7419-tool"}}],
                    3,
                ),
                entry(
                    "user",
                    [{"type": "tool_result", "tool_use_id": "u2", "is_error": False, "content": "PASS ok"}],
                    4,
                ),
            ]
            (self.claude_projects / f"{sid}.jsonl").write_text("\n".join(lines) + "\n", encoding="utf-8")

        write_error_fix_session("aaaa1111-2222-4333-8444-555555555501", 40)
        write_error_fix_session("aaaa1111-2222-4333-8444-555555555502", 25)

        sid_edit = "aaaa1111-2222-4333-8444-555555555503"
        lines = [
            json.dumps({
                "type": "user",
                "sessionId": sid_edit,
                "cwd": str(self.workspace),
                "timestamp": (now - timedelta(minutes=15)).strftime("%Y-%m-%dT%H:%M:%SZ"),
                "message": {"role": "user", "content": "Investigate scheduler.go deadlock and hermescheck_7419"},
            }),
            json.dumps({
                "type": "assistant",
                "sessionId": sid_edit,
                "cwd": str(self.workspace),
                "timestamp": (now - timedelta(minutes=14)).strftime("%Y-%m-%dT%H:%M:%SZ"),
                "message": {
                    "role": "assistant",
                    "content": [
                        {"type": "text", "text": "Inspecting scheduler.go lock ordering."},
                        {
                            "type": "tool_use",
                            "id": "e1",
                            "name": "Edit",
                            "input": {
                                "file_path": str(self.worker_file),
                                "old_string": "package app",
                                "new_string": "package app // fixed",
                            },
                        },
                    ],
                },
            }),
            json.dumps({
                "type": "user",
                "sessionId": sid_edit,
                "cwd": str(self.workspace),
                "timestamp": (now - timedelta(minutes=13)).strftime("%Y-%m-%dT%H:%M:%SZ"),
                "message": {
                    "role": "user",
                    "content": [{"type": "tool_result", "tool_use_id": "e1", "is_error": False, "content": "ok"}],
                },
            }),
            json.dumps({
                "type": "assistant",
                "sessionId": sid_edit,
                "cwd": str(self.workspace),
                "timestamp": (now - timedelta(minutes=12)).strftime("%Y-%m-%dT%H:%M:%SZ"),
                "message": {
                    "role": "assistant",
                    "content": "Resolved deadlock in scheduler.go by acquiring queue mutex before state lock.",
                },
            }),
        ]
        (self.claude_projects / f"{sid_edit}.jsonl").write_text("\n".join(lines) + "\n", encoding="utf-8")

    def test_full_provider_lifecycle_against_real_binary(self):
        with mock.patch.dict(os.environ, self.env_overrides):
            indexed = subprocess.run(
                [self._deja_bin, "index"],
                cwd=str(self.workspace),
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(indexed.returncode, 0, indexed.stderr or indexed.stdout)

            prov = self.mod.DejaMemoryProvider()
            self.assertTrue(prov.is_available())

            agent = _FakeAgent(suppress_status_output=False)
            prov.initialize(
                "hermes-live-1",
                platform="cli",
                status_callback=agent._emit_status,
                cwd=str(self.workspace),
            )

            # on_memory_write persists a tagged note via the real binary.
            marker = "hermes_note_marker_8392"
            prov.on_memory_write("add", "memory", f"Always run hermescheck_7419 ({marker}) after scheduler.go edits")
            notes_path = self.deja_data / "notes.jsonl"
            self.assertTrue(notes_path.is_file(), "expected on_memory_write to write notes.jsonl")
            self.assertIn(marker, notes_path.read_text(encoding="utf-8"))

            # prefetch on first turn returns recalled history and populates recall_status.
            prefetched = prov.prefetch("scheduler.go hermescheck_7419")
            self.assertTrue(prefetched, "expected live prefetch output from indexed sessions")
            self.assertTrue(self.mod._HOOK_EXT)

            status = prov.recall_status()
            self.assertIsNotNone(status)
            self.assertTrue(status.provider_label.startswith("deja"))
            self.assertGreaterEqual(status.count, 0)

            # handle_tool_call exercises deja_recall, deja_fix, deja_blame, and unknown tool.
            recall_res = json.loads(prov.handle_tool_call("deja_recall", {"query": "hermescheck_7419"}))
            self.assertIn("hermescheck_7419", recall_res.get("result", ""))

            blame_res = json.loads(prov.handle_tool_call("deja_blame", {"path": str(self.worker_file)}))
            self.assertIn("scheduler.go", blame_res.get("result", ""))

            fix_res = json.loads(
                prov.handle_tool_call("deja_fix", {"error": "zsh:1: command not found: hermescheck_7419"})
            )
            self.assertIn("hermescheck_7419-tool", fix_res.get("result", ""))

            unknown_res = json.loads(prov.handle_tool_call("deja_unknown", {}))
            self.assertIn("unknown tool", unknown_res.get("error", ""))

            # Compression lifecycle: on_pre_compress buffers messages, compression switch flushes precompact.
            self.assertEqual(
                prov.on_pre_compress([
                    {"role": "user", "content": "working on scheduler.go"},
                    {"role": "assistant", "content": "checked lock order"},
                ]),
                "",
            )
            prov.on_session_switch("hermes-live-2", reason="compression", cwd=str(self.workspace))
            self.assertEqual(prov._session_id, "hermes-live-2")
            self.assertIsNone(prov._compressing)

            # Reset switch re-arms first-turn digest and clears prior notes.
            prov.on_session_switch("hermes-live-3", reset=True, cwd=str(self.workspace))
            self.assertTrue(prov._first_turn)
            self.assertEqual(prov._held_notes, [])

            # on_session_end clears live session stamp without error.
            prov.on_session_end([])


if __name__ == "__main__":
    unittest.main(verbosity=2)
