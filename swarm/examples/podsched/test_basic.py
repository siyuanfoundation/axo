"""Quick sanity check visible to workers."""

from __future__ import annotations

import time
from collections import defaultdict

from scheduler import schedule
from workload import NodeCapacity, Pod, get_small_workload


def check_valid(pods: list[Pod], cap: NodeCapacity, placement: dict[str, int]) -> int:
    assert len(placement) == len(pods), f"expected {len(pods)} pods, got {len(placement)}"
    by_node: dict[int, list[Pod]] = defaultdict(list)
    for pod in pods:
        assert pod.id in placement, f"missing pod {pod.id}"
        nid = placement[pod.id]
        assert isinstance(nid, int) and nid >= 0, f"invalid node id {nid}"
        by_node[nid].append(pod)

    for nid, npods in by_node.items():
        cpu = sum(p.cpu for p in npods)
        mem = sum(p.mem for p in npods)
        gpu = sum(p.gpu for p in npods)
        assert cpu <= cap.cpu, f"node {nid} cpu overcommit: {cpu} > {cap.cpu}"
        assert mem <= cap.mem, f"node {nid} mem overcommit: {mem} > {cap.mem}"
        assert gpu <= cap.gpu, f"node {nid} gpu overcommit: {gpu} > {cap.gpu}"
        seen: set[str] = set()
        for p in npods:
            if p.anti_affinity_group:
                assert p.anti_affinity_group not in seen, (
                    f"node {nid} anti-affinity conflict: {p.anti_affinity_group}"
                )
                seen.add(p.anti_affinity_group)
    return len(by_node)


def main() -> None:
    pods, cap = get_small_workload()
    t0 = time.perf_counter()
    placement = schedule(pods, cap)
    ms = (time.perf_counter() - t0) * 1000
    nodes = check_valid(pods, cap, placement)
    print(f"small workload OK: nodes={nodes} runtime_ms={ms:.1f}")


if __name__ == "__main__":
    main()
