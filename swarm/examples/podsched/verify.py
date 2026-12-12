#!/usr/bin/env python3
"""Isolated verifier for podsched.

Runs ONLY inside a clean, zero-egress verifier AX Task after applying a
candidate worker's git diff. Evaluates:
  1. Edge cases (empty, max-capacity, tight anti-affinity, exact fit)
  2. prod workload (500 pods) + burst workload (350 pods)
  3. Hard constraints (all pods placed once, CPU/mem/GPU limits, anti-affinity)
  4. Runtime budget (<= 1.0s combined)
  5. Node-count target (total_nodes <= 218; baseline = 236, lower bound = 210)
"""

from __future__ import annotations

import os
import sys
import time
from collections import defaultdict

WORKSPACE_DIR = os.environ.get("PODSCHED_DIR", "/workspace/podsched")
if WORKSPACE_DIR not in sys.path:
    sys.path.insert(0, WORKSPACE_DIR)

from scheduler import schedule  # noqa: E402
from workload import NodeCapacity, Pod, get_burst_workload, get_prod_workload  # noqa: E402

BASELINE_NODES = 236
TARGET_NODES = 218
LOWER_BOUND_NODES = 210
MAX_RUNTIME_MS = 1000.0


def validate_placement(
    name: str, pods: list[Pod], cap: NodeCapacity, placement: dict[str, int]
) -> tuple[bool, int, str]:
    if not isinstance(placement, dict):
        return False, 0, f"{name}: placement must be dict, got {type(placement).__name__}"
    if len(placement) != len(pods):
        return False, 0, f"{name}: expected {len(pods)} pods, got {len(placement)}"

    by_node: dict[int, list[Pod]] = defaultdict(list)
    for pod in pods:
        if pod.id not in placement:
            return False, 0, f"{name}: missing pod {pod.id}"
        nid = placement[pod.id]
        if not isinstance(nid, int) or isinstance(nid, bool) or nid < 0:
            return False, 0, f"{name}: invalid node id {nid!r} for {pod.id}"
        by_node[nid].append(pod)

    for nid, npods in by_node.items():
        cpu = sum(p.cpu for p in npods)
        mem = sum(p.mem for p in npods)
        gpu = sum(p.gpu for p in npods)
        if cpu > cap.cpu:
            return False, 0, f"{name}: node {nid} cpu overcommit ({cpu} > {cap.cpu})"
        if mem > cap.mem:
            return False, 0, f"{name}: node {nid} mem overcommit ({mem} > {cap.mem})"
        if gpu > cap.gpu:
            return False, 0, f"{name}: node {nid} gpu overcommit ({gpu} > {cap.gpu})"
        seen: set[str] = set()
        for p in npods:
            if p.anti_affinity_group:
                if p.anti_affinity_group in seen:
                    return (
                        False,
                        0,
                        f"{name}: node {nid} anti-affinity conflict on {p.anti_affinity_group}",
                    )
                seen.add(p.anti_affinity_group)

    return True, len(by_node), "ok"


def check_edge_cases() -> tuple[bool, str]:
    cap = NodeCapacity()

    # 1. Empty workload
    ok, nodes, msg = validate_placement("edge-empty", [], cap, schedule([], cap))
    if not ok or nodes != 0:
        return False, f"edge-empty failed: {msg} (nodes={nodes})"

    # 2. Single full-capacity pod
    full = [Pod("full-0", cpu=cap.cpu, mem=cap.mem, gpu=cap.gpu, anti_affinity_group="g1")]
    ok, nodes, msg = validate_placement("edge-full", full, cap, schedule(full, cap))
    if not ok or nodes != 1:
        return False, f"edge-full failed: {msg} (nodes={nodes})"

    # 3. Tight anti-affinity: 6 tiny pods in the same group must occupy 6 nodes
    aa_pods = [Pod(f"aa-{i}", cpu=100, mem=128, gpu=0, anti_affinity_group="singleton") for i in range(6)]
    ok, nodes, msg = validate_placement("edge-aa", aa_pods, cap, schedule(aa_pods, cap))
    if not ok or nodes != 6:
        return False, f"edge-aa failed: {msg} (nodes={nodes})"

    # 4. Exact complementary fit: 2 pods summing to exact node capacity
    comp = [
        Pod("comp-0", cpu=12000, mem=4096, gpu=1),
        Pod("comp-1", cpu=4000, mem=28672, gpu=1),
    ]
    ok, nodes, msg = validate_placement("edge-comp", comp, cap, schedule(comp, cap))
    if not ok:
        return False, f"edge-comp failed: {msg}"

    return True, "4/4"


def main() -> int:
    ok, edge_msg = check_edge_cases()
    if not ok:
        print(f"VERDICT=FAIL reason={edge_msg}")
        return 1

    prod_pods, prod_cap = get_prod_workload()
    burst_pods, burst_cap = get_burst_workload()

    t0 = time.perf_counter()
    prod_pl = schedule(prod_pods, prod_cap)
    burst_pl = schedule(burst_pods, burst_cap)
    runtime_ms = (time.perf_counter() - t0) * 1000.0

    ok_p, prod_nodes, msg_p = validate_placement("prod", prod_pods, prod_cap, prod_pl)
    if not ok_p:
        print(f"VERDICT=FAIL reason={msg_p}")
        return 1

    ok_b, burst_nodes, msg_b = validate_placement("burst", burst_pods, burst_cap, burst_pl)
    if not ok_b:
        print(f"VERDICT=FAIL reason={msg_b}")
        return 1

    total_nodes = prod_nodes + burst_nodes
    saved = BASELINE_NODES - total_nodes
    gap_to_lb = total_nodes - LOWER_BOUND_NODES

    if runtime_ms > MAX_RUNTIME_MS:
        print(
            f"VERDICT=FAIL total_nodes={total_nodes} prod={prod_nodes} burst={burst_nodes} "
            f"runtime_ms={runtime_ms:.1f} reason=timeout(>{MAX_RUNTIME_MS:.0f}ms)"
        )
        return 1

    verdict = "PASS" if total_nodes <= TARGET_NODES else "FAIL"
    reason = "target_met" if verdict == "PASS" else f"above_target({total_nodes}>{TARGET_NODES})"
    print(
        f"VERDICT={verdict} total_nodes={total_nodes} prod={prod_nodes} burst={burst_nodes} "
        f"baseline={BASELINE_NODES} target={TARGET_NODES} saved={saved} gap_to_lb={gap_to_lb} "
        f"runtime_ms={runtime_ms:.1f} edges={edge_msg} reason={reason}"
    )
    return 0 if verdict == "PASS" else 1


if __name__ == "__main__":
    raise SystemExit(main())
