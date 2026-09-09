#!/usr/bin/env python3
"""Drive the backend over AppLoad's SOCK_SEQPACKET protocol against the mock
Tesserae server: configure, pair by discovery, receive a painted frame, then
confirm the follow-up poll answers 304 and the config file is private."""
import json
import os
import signal
import socket
import struct
import subprocess
import sys
import tempfile
import time
from pathlib import Path

MSG_INIT = 1
MSG_SAVE = 2
MSG_REFRESH = 4
MSG_STATE = 101
MSG_IMAGE = 102
MSG_STATUS = 103
MSG_HISTORY = 105
SYSTEM_TERMINATE = 0xFFFFFFFF


def send(conn, kind, payload=""):
    data = payload.encode()
    conn.send(struct.pack("<II", kind, len(data)))
    # AppLoad's C++ sender emits a second sequence packet even for an empty
    # QString. The production backend must consume it.
    conn.send(data)


def receive(conn, timeout=15):
    conn.settimeout(timeout)
    header = conn.recv(8)
    if len(header) != 8:
        raise RuntimeError(f"short header: {len(header)}")
    kind, length = struct.unpack("<II", header)
    payload = conn.recv(length).decode() if length else ""
    return kind, json.loads(payload or "{}")


def wait_for(conn, expected, timeout=30, predicate=None):
    deadline = time.monotonic() + timeout
    seen = []
    while time.monotonic() < deadline:
        kind, payload = receive(conn, max(1, deadline - time.monotonic()))
        seen.append((kind, payload))
        if kind == expected and (predicate is None or predicate(payload)):
            return payload, seen
    raise TimeoutError(f"message {expected} not received; saw {seen}")


def main():
    if len(sys.argv) != 3:
        raise SystemExit("usage: appload_harness.py BACKEND MOCK_SERVER")
    backend, mock_bin = map(Path, sys.argv[1:])
    with tempfile.TemporaryDirectory(prefix="tesserae-integration-") as td:
        root = Path(td)
        home = root / "home"
        home.mkdir(mode=0o700)
        sock_path = str(root / "appload.sock")
        listener = socket.socket(socket.AF_UNIX, socket.SOCK_SEQPACKET)
        listener.bind(sock_path)
        listener.listen(1)
        mock = subprocess.Popen([str(mock_bin), "-listen", "127.0.0.1:19988", "-register-after", "1", "-format", "gray4", "-panel", "1404x1872", "-next-poll", "60"], stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
        try:
            for _ in range(50):
                try:
                    with socket.create_connection(("127.0.0.1", 19988), timeout=.1):
                        break
                except OSError:
                    time.sleep(.1)
            else:
                raise RuntimeError("mock server did not start")
            env = dict(os.environ, HOME=str(home))
            proc = subprocess.Popen([str(backend), sock_path], env=env)
            conn, _ = listener.accept()
            try:
                send(conn, MSG_INIT)
                state, _ = wait_for(conn, MSG_STATE)
                assert state["paired"] is False, state
                assert state["phase"] == "unconfigured", state
                config = state["config"]
                config.update({"server_url": "http://127.0.0.1:19988", "device_id": "harness-rm2", "device_name": "Harness", "power_mode": "awake"})
                send(conn, MSG_SAVE, json.dumps(config))
                # Discovery: first announce is answered unregistered, the retry
                # (after retry_after_s = 1) is claimed.
                state, _ = wait_for(conn, MSG_STATE, timeout=40, predicate=lambda s: s.get("paired") is True)
                assert state["phase"] == "paired", state
                assert state["config"]["device_token"] == "********", "token must be masked"
                image, seen = wait_for(conn, MSG_IMAGE, timeout=40, predicate=lambda i: not i.get("cached"))
                image_path = Path(image["path"].removeprefix("file://"))
                assert image_path.is_file() and image_path.stat().st_size > 1000, image
                assert image_path.suffix == ".png", image
                state, _ = wait_for(conn, MSG_STATE, timeout=20, predicate=lambda s: s.get("frame", {}).get("format") == "bin/gray4")
                assert state["frame"]["width"] == 1404 and state["frame"]["height"] == 1872, state["frame"]
                assert state["next_poll_s"] == 60, state
                # A second poll must answer 304 and keep the same frame.
                send(conn, MSG_REFRESH)
                history, _ = wait_for(conn, MSG_HISTORY, timeout=30, predicate=lambda h: any("304" in e.get("detail", "") for e in h))
                cfg_path = home / ".config/tesserae-remarkable/config.json"
                assert cfg_path.stat().st_mode & 0o777 == 0o600
                saved = json.loads(cfg_path.read_text())
                assert saved["device_token"] == "mock-token", saved
                assert saved["paired_kind"] == "remarkable_2", saved
                send(conn, SYSTEM_TERMINATE)
                proc.wait(timeout=10)
                assert proc.returncode == 0
                print(json.dumps({"ok": True, "image": str(image_path), "bytes": image_path.stat().st_size, "messages_seen": len(seen)}))
            except Exception:
                log = home / ".local/share/tesserae-remarkable/tesserae.log"
                if log.exists():
                    print("---- backend log ----\n" + log.read_text()[-6000:], file=sys.stderr)
                raise
            finally:
                conn.close()
                if proc.poll() is None:
                    proc.send_signal(signal.SIGTERM)
                    proc.wait(timeout=10)
        finally:
            mock.terminate()
            mock.wait(timeout=10)
            listener.close()


if __name__ == "__main__":
    main()
