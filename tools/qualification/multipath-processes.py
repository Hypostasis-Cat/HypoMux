"""Exercise the built command-line programs using IPv4 loopback only.

No shell, system proxy, network settings or external server required.
All credentials and generated files live in one temporary directory.
"""

import argparse
import hashlib
import json
import os
import secrets
import socket
import struct
import subprocess
import tempfile
from contextlib import ExitStack
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
LOCAL = "127.0.0.1"
SERVICE = "192.0.2.1"
HEADER = struct.Struct(">4s16sQQqq")
RECEIPT = struct.Struct(">16sQ32sqqQ32s")
RUN_FLAGS = getattr(subprocess, "CREATE_NO_WINDOW", 0)


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def exact(sock, count):
    data = bytearray()
    while len(data) < count:
        part = sock.recv(count - len(data))
        require(part, "unexpected EOF")
        data.extend(part)
    return bytes(data)


def through_proxy(port, user, password, wrong_auth=False, wrong_dest=False):
    """An independent SOCKS5 + HMB1 implementation for protocol compatibility."""
    with socket.create_connection((LOCAL, port), timeout=8) as sock:
        sock.sendall(b"\x05\x01\x02")
        require(exact(sock, 2) == b"\x05\x02", "authentication method")
        if wrong_auth:
            password = secrets.token_hex(16).encode()
        sock.sendall(bytes([1, len(user)]) + user + bytes([len(password)]) + password)
        status = exact(sock, 2)
        if wrong_auth:
            require(status == b"\x01\x01", "wrong local credentials accepted")
            return None
        require(status == b"\x01\x00", "valid local credentials rejected")
        dest = LOCAL if wrong_dest else SERVICE
        sock.sendall(b"\x05\x01\x00\x01" + socket.inet_aton(dest) + struct.pack(">H", 7443))
        status = exact(sock, 10)
        if wrong_dest:
            require(status[:2] == b"\x05\x02", "unauthorized destination accepted")
            return None
        require(status[:4] == b"\x05\x00\x00\x01", "CONNECT failed")
        nonce = secrets.token_bytes(16)
        upload = secrets.token_bytes(65537)
        down_size = 81921
        sock.sendall(HEADER.pack(b"HMB\x01", nonce, len(upload), down_size, 0, 0))
        sock.sendall(upload)
        sock.shutdown(socket.SHUT_WR)
        download = exact(sock, down_size)
        answer = RECEIPT.unpack(exact(sock, RECEIPT.size))
        require(not sock.recv(1), "excess data after receipt")
        require(answer[0] == nonce and answer[1] > 0, "request or accept ID")
        require(answer[2] == hashlib.sha256(upload).digest(), "upload digest")
        require(answer[5] == len(upload), "measured upload size")
        require(answer[6] == hashlib.sha256(download).digest(), "download digest")
        return nonce.hex(), answer[1], len(upload) + down_size


def run(binary_dir, template):
    suffix = ".exe" if os.name == "nt" else ""
    bench = str((binary_dir / ("hypomux-mpbench" + suffix)).resolve(strict=True))
    server = str((binary_dir / ("hypomux-server" + suffix)).resolve(strict=True))
    plan = json.loads(template.read_text(encoding="utf-8"))
    require([n["id"] for n in plan["nodes"]] == ["first", "second"], "expected lab example")
    require(all(a["source_ipv4"] == LOCAL and a["if_index"] == 0 for a in plan["adapters"]),
            "only simulated loopback sources allowed")
    results = {}
    with tempfile.TemporaryDirectory(prefix="hypomux-processes-") as home, ExitStack() as stack:
        def command(*args):
            p = subprocess.run(args, cwd=home, check=True, capture_output=True, timeout=15,
                               creationflags=RUN_FLAGS)
            return json.loads(p.stdout)

        def start(*args, secret=None):
            proc = stack.enter_context(subprocess.Popen(
                args, cwd=home, stdin=subprocess.PIPE if secret else subprocess.DEVNULL,
                stdout=subprocess.PIPE, stderr=subprocess.PIPE, creationflags=RUN_FLAGS,
            ))

            def stop():
                if proc.poll() is None:
                    proc.terminate()
                    proc.wait(timeout=5)

            stack.callback(stop)
            if secret:
                proc.stdin.write(secret + b"\n")
                proc.stdin.close()
                proc.stdin = None
            first = proc.stdout.readline()
            require(not secret or secret.split(b":", 1)[1] not in first, "secret in readiness log")
            event = json.loads(first)
            require(event["event"] == "ready", "missing readiness")
            return proc, event

        def finish(proc):
            output, error = proc.communicate(timeout=23)
            require(proc.returncode == 0, "process exit")
            return [json.loads(line) for line in output.splitlines()], output + error

        nodes = {}
        for n, extra in zip(plan["nodes"], ["", "_b"], strict=True):
            device, node = "device" + extra, "node" + extra
            require(n["identity"] == device and n["peer"] == node + "/identity.pem",
                    "example identity paths changed")
            command(bench, "init", "-identity", device)
            command(server, "init", "-identity", node)
            p, ready = start(server, "serve", "-listen", LOCAL + ":0", "-identity", node,
                             "-peer", device + "/identity.pem", "-lifetime", "20s",
                             "-budget", str(8 << 20), "-kbps", "12000",
                             "-node-up-kbps", "20000", "-node-down-kbps", "20000")
            n["endpoint"] = f"{LOCAL}:{ready['data']['udp_port']}"
            nodes[n["id"]] = p
        Path(home, "plan.json").write_text(json.dumps(plan), encoding="utf-8")
        expected = {"first": {}, "second": {}}
        for name, node, paths in [("remote_a", "first", 1), ("remote_b", "second", 1),
                                  ("remote_ab", "first", 2)]:
            r = command(bench, "run", "-plan", "plan.json", "-exit", name, "-up", "327691",
                        "-down", "262151", "-kbps", "0", "-timeout", "10s")
            require(len(r["transport"]["paths"]) == paths, "wrong path set")
            require(all(v["delivered"] and v["received"] for v in r["transport"]["paths"]),
                    "missing path contribution")
            expected[node][r["test"]] = (r["accept_sequence"], r["upload"]["bytes"] + r["download"]["bytes"])

        user = secrets.token_hex(12).encode()
        password = secrets.token_hex(16).encode()
        p, event = start(bench, "proxy", "-plan", "plan.json", "-exit", "remote_ab",
                         "-target", "bench", "-port", "0", "-lifetime", "6s",
                         secret=user + b":" + password)
        port = event["tcp_port"]
        through_proxy(port, user, password, wrong_auth=True)
        through_proxy(port, user, password, wrong_dest=True)
        nonce, sequence, size = through_proxy(port, user, password)
        expected["first"][nonce] = (sequence, size)
        events, output = finish(p)
        require(password not in output and user not in output, "credentials leaked")
        require(events == [{"event": "stopped", "completed": 1, "failed": 2}], "proxy accounting")
        results["proxy"] = events[0]

        for name, p in nodes.items():
            events, output = finish(p)
            require(password not in output and user not in output, "credentials leaked")
            records = [e["data"] for e in events if e["event"] == "target"]
            flows = [e["data"] for e in events if e["event"] == "flow"]
            require(all(x["ok"] for x in records + flows), "server failure")
            require(len(records) == len(flows) == len(expected[name]), "extra or missing connection")
            received = {x["test"]: (x["accept_sequence"], x["upload_bytes"] + x["download_bytes"])
                        for x in records}
            require(received == expected[name], "node mismatch")
            summary = events[-1]["data"]
            require(events[-1]["event"] == "stopped" and summary["tcp_accepts"] == len(received),
                    "accept count mismatch")
            require(summary["reserved_bytes"] == sum(n for _, n in received.values()), "quota mismatch")
            results[name] = summary
    require(not Path(home).exists(), "temporary identity directory still exists")
    results["removed_temporary_identities"] = True
    print(json.dumps(results))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bin", type=Path, default=ROOT / ".cache" / "multipath")
    parser.add_argument("--plan", type=Path, default=ROOT / "docs" / "architecture" /
                        "multipath" / "plan.loopback.json")
    options = parser.parse_args()
    run(options.bin, options.plan)
