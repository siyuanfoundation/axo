"""Deterministic multi-dimensional Kubernetes-style pod scheduling workloads."""

from __future__ import annotations

import random
from dataclasses import dataclass


@dataclass(frozen=True)
class NodeCapacity:
    cpu: int = 16000   # millicores (16 vCPU)
    mem: int = 32768   # MiB (32 GiB)
    gpu: int = 2       # GPUs per node


@dataclass(frozen=True)
class Pod:
    id: str
    cpu: int
    mem: int
    gpu: int = 0
    anti_affinity_group: str = ""


def generate_workload(num_pods: int, seed: int, gpu_fraction: float = 0.12) -> list[Pod]:
    """Generate a realistic heterogeneous mix of pods.

    The mix intentionally creates multi-dimensional fragmentation (CPU-heavy,
    memory-heavy, GPU-bound, and HA anti-affinity services) so simple greedy
    placement leaves significant headroom for heuristic + local-search optimization.
    """
    rng = random.Random(seed)
    pods: list[Pod] = []

    # Create HA service groups whose replicas must not share a node.
    num_ha_groups = max(4, num_pods // 35)
    ha_group_sizes: dict[str, int] = {}
    for g in range(num_ha_groups):
        ha_group_sizes[f"ha-svc-{g:02d}"] = rng.randint(4, 10)

    ha_assignments: list[str] = []
    for gname, count in ha_group_sizes.items():
        ha_assignments.extend([gname] * count)
    while len(ha_assignments) < num_pods:
        ha_assignments.append("")
    rng.shuffle(ha_assignments)

    for i in range(num_pods):
        roll = rng.random()
        if roll < gpu_fraction:
            # GPU training/inference pod: 1 or 2 GPUs, moderate CPU/mem
            gpu = 2 if rng.random() < 0.25 else 1
            cpu = rng.choice([2000, 3000, 4000, 6000])
            mem = rng.choice([4096, 6144, 8192, 12288])
        elif roll < gpu_fraction + 0.30:
            # CPU-heavy batch/compute pod
            gpu = 0
            cpu = rng.choice([4500, 5500, 6500, 7500, 8500, 9500])
            mem = rng.choice([1024, 2048, 3072, 4096])
        elif roll < gpu_fraction + 0.60:
            # Memory-heavy cache/data pod
            gpu = 0
            cpu = rng.choice([1000, 1500, 2000, 2500])
            mem = rng.choice([8192, 10240, 12288, 14336, 16384, 18432])
        else:
            # Balanced microservice pod
            gpu = 0
            cpu = rng.choice([1500, 2500, 3500, 4500, 5000])
            mem = rng.choice([3072, 4096, 6144, 8192, 10240])

        pods.append(
            Pod(
                id=f"pod-{i:04d}",
                cpu=cpu,
                mem=mem,
                gpu=gpu,
                anti_affinity_group=ha_assignments[i],
            )
        )

    return pods


def get_small_workload() -> tuple[list[Pod], NodeCapacity]:
    return generate_workload(120, seed=7, gpu_fraction=0.10), NodeCapacity()


def get_prod_workload() -> tuple[list[Pod], NodeCapacity]:
    return generate_workload(500, seed=42, gpu_fraction=0.14), NodeCapacity()


def get_burst_workload() -> tuple[list[Pod], NodeCapacity]:
    return generate_workload(350, seed=99, gpu_fraction=0.22), NodeCapacity()
