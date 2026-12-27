"""Check one direct lab run offline. Use mpverify separately for the SHA-256 replay.

Shares use full-flow unique delivery including the 52 B request and 112 B receipt.
Mbps uses only application bytes in the receiver's window. UDP counters are from
the physical interfaces and exclude IP/UDP headers, deployment and management.
"""

import argparse
import json
import math
import re
from pathlib import Path
from statistics import median


def require(ok, message):
    if not ok:
        raise ValueError(message)


def uint(value):
    require(type(value) is int and value >= 0, "invalid counter")
    return value


def read(path):
    with path.open(encoding="utf-8-sig") as stream:
        return [json.loads(line) for line in stream if line.strip()]


def measurement(sample, client, target, direction):
    size = uint(target[direction + "_bytes"])
    request = "up" if direction == "upload" else "down"
    require(uint(sample.get(request, size)) == size, f"{direction} request mismatch")
    if not size:
        require(direction not in client, f"unexpected {direction}")
        return 0
    m = client[direction]
    require(size == uint(m["bytes"]) and 0 < uint(m["measured_bytes"]) <= size,
            f"{direction} size mismatch")
    require(math.isfinite(m["seconds"]) and m["seconds"] > 0 and
            math.isclose(m["mbps"], m["measured_bytes"] * 8 / 1e6 / m["seconds"], rel_tol=1e-10)
            and m["mbps"] > 0, f"invalid {direction} rate")
    # Zero means measure through EOF, with no preset time window.
    window = uint(sample.get("measure_ms", 0))
    require(not window or math.isclose(m["seconds"] * 1000, window, rel_tol=1e-12),
            f"{direction} window mismatch")
    return size


def check_paths(sample, client, node):
    order, nics = sample["order"], sample["interfaces"]
    local = client["transport"]
    require(order in ("A", "B", "AB", "BA") and set(nics) == {"A", "B", "tun"},
            "invalid interface selection")
    for name, nic in nics.items():
        counts = [uint(nic[k]) for k in ("tx", "rx", "tx_udp_bytes", "rx_udp_bytes")]
        require(uint(nic["wrong"]) == uint(nic["drop"]) == 0, f"bad capture on {name}")
        require(min(counts) > 0 if name in order else max(counts) == 0,
                f"unexpected interface activity on {name}")
        if "by_second" in nic:
            bins = nic["by_second"]
            require(isinstance(bins, dict) and all(isinstance(b, list) and len(b) == 4 for b in bins.values()),
                    f"invalid per-second capture on {name}")
            # Capture bins are tx packets, tx bytes, rx packets, rx bytes.
            observed = [sum(uint(b[i]) for b in bins.values()) for i in (0, 2, 1, 3)]
            require(observed == counts, f"per-second capture mismatch on {name}")

    paths = {}
    for name, left, right, dropped, fault in zip(
            order, local["paths"], node["paths"], client["emulated_drops"],
            client["impairments"], strict=True):
        nic = nics[name]
        up, down = uint(left["delivered"]), uint(left["received"])
        require(up == uint(right["received"]) and down == uint(right["delivered"]),
                f"path {name} peer mismatch")
        require(uint(dropped) == sum(uint(fault[k]) for k in ("cut_up", "cut_down", "queue", "random")),
                f"path {name} impairment mismatch")
        if sample["group"] in ("paced", "shared"):
            require(not any(fault.values()), "impaired path in throughput comparison")
        # QUIC snapshots precede socket close. During a simulated outage a
        # successful socket write may also have been discarded before the NIC.
        tx, rx = nic["tx_udp_bytes"], nic["rx_udp_bytes"]
        sent, received = uint(left["quic_sent"]), uint(left["quic_received"])
        # Only loss on the transmit side can lower a captured transmit count.
        missing = fault["cut_up"] + fault["queue"] + fault["random"]
        require(tx >= up and rx >= down and rx >= received and tx + 65507 * missing >= sent,
                f"path {name} NIC undercount")
        paths[name] = dict(
            up_bytes=up, down_bytes=down, up_share=up / local["committed_out"],
            down_share=down / local["committed_in"], tx_udp_bytes=tx, rx_udp_bytes=rx,
            client_quic_sent=sent, client_quic_received=received,
            server_quic_sent=uint(right["quic_sent"]), server_quic_received=uint(right["quic_received"]),
            server_drops=uint(right["drops"]), server_lost_packets=uint(right["quic_lost_packets"]),
            client_generation=uint(left["generation"]), server_generation=uint(right["generation"]),
            repair_sent=uint(right["repair_sent"]), impairments=fault)
    for key, total in (("up_bytes", "committed_out"), ("down_bytes", "committed_in")):
        require(sum(p[key] for p in paths.values()) == local[total], f"{key} contribution mismatch")
    return paths


def summarize_group(group, samples):
    compare = group in ("paced", "shared")
    rates, rounds = {}, {}
    for s in samples:
        order = "AB" if compare and s["order"] == "BA" else s["order"]
        values = rates.setdefault(order, {})
        for direction in ("upload", "download"):
            if direction in s:
                values.setdefault(direction + "_mbps", []).append(s[direction]["mbps"])
        if compare:
            require("download" in s and "upload" not in s, "expected download-only comparison")
            row = rounds.setdefault(s["round"], {})
            require(order not in row, f"duplicate {group} round/order")
            row[order] = s["download"]["mbps"]
    medians = {k: {d: median(v) for d, v in values.items()} for k, values in rates.items()}
    result = dict(count=len(samples), medians=medians)
    if compare:
        pairs, incomplete = [], []
        for number, row in sorted(rounds.items()):
            if len(row) != 3:
                incomplete.append(number)
                continue
            a, b, both = row["A"], row["B"], row["AB"]
            pairs.append(dict(round=number, mbps=row, gain=both / max(a, b), efficiency=both / (a + b)))
        result.update(pairs=pairs, incomplete_rounds=incomplete, wins=sum(p["gain"] > 1 for p in pairs),
                      median_gain=median(p["gain"] for p in pairs) if pairs else None,
                      median_efficiency=median(p["efficiency"] for p in pairs) if pairs else None)
    return result


def summarize(folder):
    samples, clients, events = [read(folder / (k + ".jsonl")) for k in ("samples", "client", "server")]
    count = len(clients)
    require(count and len(samples) == count and len(events) == 2 * count + 2, "record count mismatch")
    require(events[0]["event"] == "ready" and events[0]["data"]["mode"] == "serve"
            and events[-1]["event"] == "stopped", "expected complete serve log")
    targets, flows = {}, {}
    for event in events[1:-1]:
        data = event["data"]
        require(data["ok"] is True, "failed node event")
        if event["event"] == "target":
            targets[data["test"]] = data
        elif event["event"] == "flow":
            flows[data["transport"]["flow"]] = data["transport"]
    by_test = {s["test"]: s for s in samples}
    stop = events[-1]["data"]
    require(len(by_test) == len(flows) == len(targets) == uint(stop["tcp_accepts"]) == count,
            "duplicate or unmatched test, flow or TCP accept")
    rows, groups = [], {}
    totals = dict(count=count, upload_bytes=0, download_bytes=0, tx_udp_bytes=0, rx_udp_bytes=0)
    for seq, c in enumerate(clients, 1):
        test, local = c["test"], c["transport"]
        flow = local["flow"]
        require(c["mode"] == "run" and re.fullmatch("[0-9a-f]{32}", test)
                and re.fullmatch("[0-9a-f]{16}", flow) and int(flow, 16), "invalid run identity")
        s, target, node = by_test.pop(test), targets.pop(test), flows.pop(flow)
        require(uint(c["accept_sequence"]) == uint(target["accept_sequence"]) == seq
                and s.get("seq", seq) == seq and s.get("flow", flow) == flow, "accept or flow mismatch")
        group = s["group"]
        require(group in ("paced", "shared", "recovery", "pilot"), "unknown group")
        up, down = (measurement(s, c, target, d) for d in ("upload", "download"))
        require(up + down and up + 52 == local["committed_out"] == node["committed_in"]
                and down + 112 == local["committed_in"] == node["committed_out"], "HMB1 totals mismatch")
        paths = check_paths(s, c, node)
        row = dict(group=group, round=uint(s["round"]), order=s["order"], test=test, flow=flow,
                   accept_sequence=seq, paths=paths)
        for key in ("upload", "download"):
            if key in c:
                row[key] = c[key]
                totals[key + "_bytes"] += c[key]["bytes"]
        for key in ("tx_udp_bytes", "rx_udp_bytes"):
            row[key] = sum(p[key] for p in paths.values())
            totals[key] += row[key]
        rows.append(row)
        groups.setdefault(group, []).append(row)
    ready = events[0]["data"]
    require(totals["upload_bytes"] + totals["download_bytes"] == uint(stop["reserved_bytes"])
            <= uint(ready["budget"]), "node budget mismatch")
    if "udp_send_budget" in ready or {"udp_send_budget", "udp_sent_bytes", "udp_send_exceeded"} & stop.keys():
        limit, sent = uint(ready["udp_send_budget"]), uint(stop["udp_sent_bytes"])
        # QUIC snapshots may omit closing packets. Loss may reduce the NIC total.
        quic = sum(p["server_quic_sent"] for row in rows for p in row["paths"].values())
        require(limit == uint(stop["udp_send_budget"]) and stop["udp_send_exceeded"] is False
                and max(quic, totals["rx_udp_bytes"]) <= sent <= limit, "node UDP budget mismatch")
        totals.update(server_udp_sent_bytes=sent, server_udp_send_budget=limit)
    return dict(totals=totals, samples=rows, groups={g: summarize_group(g, r) for g, r in groups.items()})


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path)
    try:
        print(json.dumps(summarize(parser.parse_args().directory), indent=2, allow_nan=False))
    except (OSError, ValueError, KeyError, TypeError, ArithmeticError) as exc:
        parser.error(str(exc))
