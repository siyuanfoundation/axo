"""Baseline First-Fit pod scheduler.

Optimize `schedule(pods, cap)` to minimize the number of nodes used while
satisfying all resource capacities (cpu, mem, gpu) and anti-affinity groups
within a tight runtime budget (< 1.0s on 500-pod workloads).
"""

from __future__ import annotations

from workload import NodeCapacity, Pod


def schedule(pods: list[Pod], cap: NodeCapacity) -> dict[str, int]:
    """Return a mapping of pod.id -> node_id (0-indexed integers)."""
    nodes_cpu: list[int] = []
    nodes_mem: list[int] = []
    nodes_gpu: list[int] = []
    nodes_groups: list[set[str]] = []
    placement: dict[str, int] = {}

    for pod in pods:
        placed = False
        for nid in range(len(nodes_cpu)):
            if (
                nodes_cpu[nid] + pod.cpu <= cap.cpu
                and nodes_mem[nid] + pod.mem <= cap.mem
                and nodes_gpu[nid] + pod.gpu <= cap.gpu
                and (not pod.anti_affinity_group or pod.anti_affinity_group not in nodes_groups[nid])
            ):
                nodes_cpu[nid] += pod.cpu
                nodes_mem[nid] += pod.mem
                nodes_gpu[nid] += pod.gpu
                if pod.anti_affinity_group:
                    nodes_groups[nid].add(pod.anti_affinity_group)
                placement[pod.id] = nid
                placed = True
                break
        if not placed:
            nid = len(nodes_cpu)
            nodes_cpu.append(pod.cpu)
            nodes_mem.append(pod.mem)
            nodes_gpu.append(pod.gpu)
            groups = {pod.anti_affinity_group} if pod.anti_affinity_group else set()
            nodes_groups.append(groups)
            placement[pod.id] = nid

    return placement
