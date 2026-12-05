#!/usr/bin/env python3
"""Compare stdio and shared MCP using synthetic history only (macOS or Linux)."""

import argparse
from datetime import datetime, timedelta, timezone
import hashlib
import json
import os
from pathlib import Path
import select
import signal
import subprocess
import sys
import tempfile
import time


class Client:
    def __init__(self, command, cwd, env):
        self.process = subprocess.Popen(command, cwd=cwd, env=env, stdin=subprocess.PIPE,
                                        stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                                        start_new_session=True, bufsize=0)
        self.sequence = 0

    def call(self, method, params):
        self.sequence += 1
        request = {"jsonrpc": "2.0", "id": self.sequence, "method": method, "params": params}
        self.process.stdin.write((json.dumps(request) + "\n").encode())
        if not select.select([self.process.stdout], [], [], 30)[0]:
            raise RuntimeError("MCP response timed out")
        response = json.loads(self.process.stdout.readline())
        assert response.get("id") == self.sequence and "error" not in response, response
        assert not response["result"].get("isError"), response
        return response["result"]

    def close(self):
        self.process.stdin.close()
        try:
            self.process.wait(timeout=10)
        finally:
            stop(self.process)
            self.process.stdout.close()
        assert self.process.returncode == 0


def stop(process):
    try:
        os.killpg(process.pid, signal.SIGTERM)
    except ProcessLookupError:
        pass
    try:
        process.wait(timeout=10)
    except subprocess.TimeoutExpired:
        os.killpg(process.pid, signal.SIGKILL)
        process.wait(timeout=5)


def memory(pids):
    if sys.platform == "darwin":
        command = ["top", "-l", "1", "-stats", "pid,command,mem"]
        for pid in pids:
            command += ["-pid", str(pid)]
        values = {}
        for line in subprocess.check_output(command, text=True).splitlines():
            fields = line.split()
            if fields and fields[0].isdigit() and int(fields[0]) in pids:
                value = fields[2].rstrip("+-")
                values[int(fields[0])] = float(value[:-1]) * {
                    "B": 1 / 1024**2, "K": 1 / 1024, "M": 1, "G": 1024,
                }[value[-1]]
    else:
        values = {}
        for pid in pids:
            for line in Path(f"/proc/{pid}/status").read_text().splitlines():
                if line.startswith("VmRSS:"):
                    values[pid] = int(line.split()[1]) / 1024
    assert set(values) == set(pids), "a measured process exited"
    return values


def corpus(root, sessions, turns):
    digest = hashlib.sha256()
    for number in range(sessions):
        project = root / "work" / ("alpha" if number % 2 == 0 else "beta")
        (project / ".git").mkdir(parents=True, exist_ok=True)
        identity = f"synthetic-{number:06}"
        folder = root / "claude" / project.name
        folder.mkdir(parents=True, exist_ok=True)
        lines = []
        for turn in range(turns + number % 5):
            role = "user" if turn % 2 == 0 else "assistant"
            text = f"Decision uniquetopic{number:06}: cap retries at three. " + "synthetic detail " * (1 + (number * 17 + turn) % 80)
            timestamp = (datetime(2026, 1, 2, 3, tzinfo=timezone.utc) + timedelta(minutes=turn)).isoformat()
            digest.update(json.dumps({"id": identity, "project": project.name, "role": role,
                                      "timestamp": timestamp, "text": text}, sort_keys=True).encode())
            lines.append(json.dumps({"type": role, "sessionId": identity, "cwd": str(project),
                                    "timestamp": timestamp,
                                    "message": {"role": role, "content": text}}))
        (folder / f"{identity}.jsonl").write_text("\n".join(lines) + "\n")
    return digest.hexdigest()


def run_leg(root, env, control, candidate, count, shared):
    server = None
    clients = []
    try:
        if shared:
            socket = root / "mcp.sock"
            server = subprocess.Popen([str(candidate), "mcp", "--unix-socket", str(socket)],
                                      cwd=root, env=env, stdout=subprocess.DEVNULL,
                                      stderr=subprocess.DEVNULL, start_new_session=True)
            deadline = time.monotonic() + 10
            while not socket.exists():
                assert server.poll() is None and time.monotonic() < deadline, "service failed"
                time.sleep(.02)
            command = [str(candidate), "mcp", "--connect", str(socket)]
        else:
            command = [str(control), "mcp"]
        for number in range(count):
            project = root / "work" / ("alpha" if number % 2 == 0 else "beta")
            client = Client(command, project, env)
            clients.append(client)
            response = client.call("initialize", {
                "protocolVersion": "2024-11-05", "capabilities": {},
                "clientInfo": {"name": "synthetic-memory-benchmark", "version": "1"},
            })
            assert f"Active project: {project.name}" in response["instructions"]
        samples = []
        pids = [c.process.pid for c in clients]
        for _ in range(3):
            assert all(c.process.poll() is None for c in clients)
            values = memory(pids + ([server.pid] if server else []))
            client_mib = sum(values[pid] for pid in pids)
            server_mib = values[server.pid] if server else 0
            samples.append({"clients_mib": round(client_mib, 2), "server_mib": round(server_mib, 2),
                            "total_mib": round(client_mib + server_mib, 2)})
        response = clients[0].call("tools/call", {
            "name": "deja", "arguments": {"mode": "recall", "q": "uniquetopic000000",
                                          "harness": "claude", "limit": 1},
        })
        assert "synthetic-000000" in json.dumps(response)
        for client in clients:
            client.close()
        clients.clear()
        return {"deployment": "shared" if shared else "stdio", "connections": count,
                "samples": samples, "project_isolation": True, "known_recall": True}
    finally:
        for client in clients:
            stop(client.process)
            client.process.stdin.close()
            client.process.stdout.close()
        if server:
            stop(server)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--control", type=Path, required=True)
    parser.add_argument("--candidate", type=Path, required=True)
    parser.add_argument("--clients", type=int, default=45)
    parser.add_argument("--sessions", type=int, default=6000)
    parser.add_argument("--turns", type=int, default=64)
    args = parser.parse_args()
    args.control = args.control.resolve(strict=True)
    args.candidate = args.candidate.resolve(strict=True)
    assert sys.platform in ("darwin", "linux"), "benchmark supports macOS or Linux"
    assert 1 <= args.clients <= 100 and 2 <= args.sessions <= 100000 and 2 <= args.turns <= 200
    with tempfile.TemporaryDirectory(prefix="mcpb-", dir="/tmp") as temp:
        root = Path(temp)
        root.chmod(0o700)
        env = {key: value for key, value in os.environ.items() if key in ("PATH", "TMPDIR", "LANG")}
        env.update(HOME=str(root / "home"), USERPROFILE=str(root / "home"),
                   XDG_CONFIG_HOME=str(root / "config"), XDG_CACHE_HOME=str(root / "cache"),
                   DEJA_CLAUDE_ROOT=str(root / "claude"), DEJA_INDEX_DIR=str(root / "index"),
                   DEJA_STORES="claude", DEJA_SEARCH_ONLY="1", DEJA_OFFLINE="1",
                   DEJA_NO_AUTO_INDEX="1", GOMAXPROCS="4", DEJA_NOW="2026-01-03T00:00:00Z")
        (root / "home").mkdir()
        digest = corpus(root, args.sessions, args.turns)
        subprocess.run([str(args.candidate), "index"], env=env, cwd=root,
                       stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, check=True, timeout=180)
        for shared in (False, True, True, False):
            result = run_leg(root, env, args.control.resolve(), args.candidate.resolve(), args.clients, shared)
            print(json.dumps({"corpus_sha256": digest, "sessions": args.sessions, "minimum_messages_per_session": args.turns,
                              "sampler": "top MEM MiB" if sys.platform == "darwin" else "Linux VmRSS MiB",
                              "driver": "synthetic protocol client; no Cursor/model/private history",
                              "result": result}), flush=True)


if __name__ == "__main__":
    main()
