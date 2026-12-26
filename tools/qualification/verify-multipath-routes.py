"""Offline consistency checks for the two fixed-budget 2026-12-26 trials.
Does not open sockets, recover payloads or authenticate the origin of logs.
"""
from pathlib import Path
import json
import math
import sys


def check(root):
    if not __debug__:
        raise SystemExit("Use a normal Python interpreter without -O")
    items = [json.loads(line) for line in (root / "summary.jsonl").read_text().splitlines()]
    assert [item["event"] for item in items] == ["verified", "lease", "verified", "verified", "data", "cleanup", "local"]
    peer, lease, paced, shared, total, cleanup, local = items
    assert peer["unique"] == lease["sources"] == 2 and peer["counts"] == {"A": 2, "B": 2}
    assert cleanup["lease_seconds"] < lease["timer"] < lease["expiry"] <= 480
    assert set(cleanup["checks"]) == {"original_handles", "rule_absent", "set_absent", "timer_absent",
                                      "port_released", "directory_removed", "services_active"}
    assert all(cleanup["checks"].values()) and local["removed"]
    app = udp = 0
    ids = set()
    for name, obs in [("paced", paced), ("shared", shared)]:
        row = json.loads((root / (name + ".json")).read_text())
        c, f, t, n, stop = [row[k] for k in ("client", "flow", "target", "samples", "stopped")]
        stats = f["transport"]
        assert obs["group"] == name and c["test"] == t["test"] and c["test"] not in ids
        ids.add(c["test"])
        assert t["ok"] and f["ok"] and t["accept_sequence"] == c["accept_sequence"] == stop["tcp_accepts"] == 1
        assert t["upload_bytes"] == c["upload_bytes"] == stats["committed_in"] - 52 == 32768
        assert t["download_bytes"] == c["download_bytes"] == stats["committed_out"] - 112 == 1310720
        assert math.isclose(c["download_mbps"], c["download_bytes"] * 8e-6 / c["download_seconds"])
        assert len(stats["paths"]) == 2 and obs["adaptive"] == stats["adaptive"]
        assert obs["delivered"] == [p["delivered"] for p in stats["paths"]]
        assert min(obs["delivered"]) > 0 and sum(obs["delivered"]) == stats["committed_out"]
        assert all(n[k]["tx"] > 0 and n[k]["rx"] > 0 for k in ("A", "B"))
        assert not n["tun"]["tx"] and not n["tun"]["rx"]
        assert all(a["wrong"] == a["drop"] == 0 for a in n.values())
        assert sum(a["rx_udp_bytes"] + a["tx_udp_bytes"] for a in n.values()) == obs["udp_bytes"]
        assert stop["udp_sent_bytes"] <= stop["udp_send_budget"] and not stop["udp_send_exceeded"]
        assert stop["reserved_bytes"] == obs["app_bytes"] == c["upload_bytes"] + c["download_bytes"]
        app += obs["app_bytes"]
        udp += obs["udp_bytes"]
        print(name, round(c["download_mbps"], 3), "Mbps", stats["adaptive"]["state"], obs["delivered"])
    assert app == total["app_bytes"] <= 8 << 20 and udp == total["udp_bytes"]
    print("Verified both records and cleanup.", app, "application bytes,", udp, "UDP payload bytes")


if __name__ == "__main__":
    check(Path(sys.argv[1]) if len(sys.argv) > 1 else Path(__file__).resolve().parent / "real")
