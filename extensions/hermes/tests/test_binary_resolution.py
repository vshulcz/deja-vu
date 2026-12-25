"""Where the provider looks for the deja binary, and tool calls that ask nothing."""

import json
import os
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent))
from test_provider import _load_hermes_module  # noqa: E402

UNIX_HOME = "/home/ann"
WIN_HOME = "C:\\Users\\ann"
LOCAL = WIN_HOME + "\\AppData\\Local"


class ResolveDejaTest(unittest.TestCase):
    def setUp(self):
        self.mod = _load_hermes_module()

    def resolve(self, installed=(), env=None, os_name="posix", on_path=None):
        on_path = on_path or {}
        return self.mod.resolve_deja(
            env=env or {},
            os_name=os_name,
            home=WIN_HOME if os_name == "nt" else UNIX_HOME,
            which=on_path.get,
            is_exec=lambda path: path in installed,
        )

    def test_deja_bin_wins_over_path_and_install_locations(self):
        found = self.resolve(
            installed=("/custom/deja", "/usr/local/bin/deja"),
            env={"DEJA_BIN": "  /custom/deja  "},
            on_path={"deja": "/usr/bin/deja"},
        )
        self.assertEqual(found, "/custom/deja")

    def test_bare_deja_bin_is_looked_up_on_path(self):
        found = self.resolve(
            env={"DEJA_BIN": "deja-dev"},
            on_path={"deja": "/usr/bin/deja", "deja-dev": "/opt/deja-dev"},
        )
        self.assertEqual(found, "/opt/deja-dev")

    def test_unusable_or_blank_deja_bin_falls_back_to_path(self):
        for value in ("/gone/deja", "deja-gone", "   ", ""):
            with self.subTest(value=value):
                found = self.resolve(env={"DEJA_BIN": value}, on_path={"deja": "/usr/bin/deja"})
                self.assertEqual(found, "/usr/bin/deja")

    def test_windows_deja_bin_with_backslashes_is_a_path(self):
        chosen = "D:\\tools\\deja.exe"
        self.assertEqual(self.resolve((chosen,), {"DEJA_BIN": chosen}, "nt"), chosen)

    def test_path_wins_over_install_locations(self):
        found = self.resolve(installed=("/usr/local/bin/deja",), on_path={"deja": "/nix/deja"})
        self.assertEqual(found, "/nix/deja")

    def test_unix_install_locations(self):
        for path in (
            UNIX_HOME + "/.local/bin/deja",
            "/usr/local/bin/deja",
            "/opt/homebrew/bin/deja",
            "/usr/bin/deja",
            UNIX_HOME + "/go/bin/deja",
            UNIX_HOME + "/.cargo/bin/deja",
            "/home/linuxbrew/.linuxbrew/bin/deja",
        ):
            with self.subTest(path=path):
                self.assertEqual(self.resolve(installed=(path,)), path)

    def test_windows_install_locations(self):
        env = {"USERPROFILE": WIN_HOME, "LOCALAPPDATA": LOCAL, "SCOOP": "D:\\scoop"}
        for path in (
            LOCAL + "\\deja\\bin\\deja.exe",
            LOCAL + "\\Programs\\deja\\deja.exe",
            LOCAL + "\\Microsoft\\WinGet\\Links\\deja.exe",
            WIN_HOME + "\\.local\\bin\\deja.exe",
            WIN_HOME + "\\go\\bin\\deja.exe",
            WIN_HOME + "\\.cargo\\bin\\deja.exe",
            WIN_HOME + "\\scoop\\shims\\deja.exe",
            "D:\\scoop\\shims\\deja.exe",
        ):
            with self.subTest(path=path):
                self.assertEqual(self.resolve((path,), env, "nt"), path)

    def test_windows_locations_without_the_variables(self):
        path = LOCAL + "\\deja\\bin\\deja.exe"
        self.assertEqual(self.resolve((path,), {}, "nt"), path)

    def test_nothing_installed_is_none(self):
        self.assertIsNone(self.resolve())
        self.assertIsNone(self.resolve(os_name="nt"))

    @unittest.skipIf(os.name == "nt", "Windows has no execute bit")
    def test_file_without_the_execute_bit_is_not_deja(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = os.path.join(tmp, "deja")
            Path(path).write_text("#!/bin/sh\n", encoding="utf-8")
            os.chmod(path, 0o644)
            self.assertFalse(self.mod._is_exec(path))
            os.chmod(path, 0o755)
            self.assertTrue(self.mod._is_exec(path))

    @unittest.skipIf(os.name == "nt", "makes a POSIX script")
    def test_real_lookup_uses_the_given_path_only(self):
        with tempfile.TemporaryDirectory() as tmp:
            tmp = os.path.realpath(tmp)
            installed = os.path.join(tmp, "deja")
            Path(installed).write_text("#!/bin/sh\n", encoding="utf-8")
            os.chmod(installed, 0o755)
            nowhere = os.path.join(tmp, "home")
            none = lambda path: False  # noqa: E731
            with mock.patch.dict(os.environ, {"PATH": ""}):
                self.assertEqual(self.mod.resolve_deja(env={"PATH": tmp}, home=nowhere, is_exec=none), installed)
            with mock.patch.dict(os.environ, {"PATH": tmp}):
                self.assertIsNone(self.mod.resolve_deja(env={}, home=nowhere, is_exec=none))
                self.assertEqual(self.mod.resolve_deja(home=nowhere, is_exec=none), installed)

    @unittest.skipIf(os.name == "nt", "makes a POSIX script")
    def test_relative_deja_bin_runs_from_another_directory(self):
        with tempfile.TemporaryDirectory() as host, tempfile.TemporaryDirectory() as project:
            os.mkdir(os.path.join(host, "bin"))
            script = os.path.join(host, "bin", "deja")
            Path(script).write_text("#!/bin/sh\necho found\n", encoding="utf-8")
            os.chmod(script, 0o755)
            self.addCleanup(os.chdir, os.getcwd())
            os.chdir(host)
            for env in ({"DEJA_BIN": "./bin/deja"}, {"DEJA_BIN": "", "PATH": "bin"}):
                with self.subTest(env=env), mock.patch.dict(os.environ, env):
                    self.assertEqual(self.mod._deja(["recall"], cwd=project), "found")
            os.chdir(project)


class ProviderBinaryTest(unittest.TestCase):
    def setUp(self):
        self.mod = _load_hermes_module()
        self.mod._HOOK_EXT = None
        self.prov = self.mod.DejaMemoryProvider()

    def spawned(self):
        with mock.patch.object(self.mod.subprocess, "run") as run:
            self.mod._run_deja(["recall"])
        return run.call_args.args[0]

    def test_resolved_binary_is_available_and_spawned(self):
        with mock.patch.object(self.mod, "resolve_deja", return_value="/opt/homebrew/bin/deja"):
            self.assertTrue(self.prov.is_available())
            self.assertEqual(self.spawned(), ["/opt/homebrew/bin/deja", "recall"])

    def test_no_binary_is_unavailable(self):
        with mock.patch.object(self.mod, "resolve_deja", return_value=None):
            self.assertFalse(self.prov.is_available())
            self.assertEqual(self.spawned(), ["deja", "recall"])

    def test_overridden_deja_is_used_as_it_is(self):
        self.mod.DEJA = sys.executable
        with mock.patch.object(self.mod, "resolve_deja", side_effect=AssertionError("resolved")):
            self.assertTrue(self.prov.is_available())
            self.assertEqual(self.spawned(), [sys.executable, "recall"])

    def test_blank_tool_arguments_start_nothing(self):
        with mock.patch.object(self.mod, "_run_deja", side_effect=AssertionError("spawned")) as run:
            for tool, key in (("deja_recall", "query"), ("deja_fix", "error"), ("deja_blame", "path")):
                for args in ({}, {key: None}, {key: " \n\t"}):
                    with self.subTest(tool=tool, args=args):
                        got = json.loads(self.prov.handle_tool_call(tool, args))
                        self.assertIn(tool + " needs", got["error"])
            run.assert_not_called()


if __name__ == "__main__":
    unittest.main()
