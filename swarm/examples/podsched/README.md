# podsched — Multi-Dimensional Cluster Pod Scheduler

Optimize `scheduler.py`'s `schedule(pods, cap)` function to pack heterogeneous
Kubernetes-style pods (CPU, memory, GPU, and HA anti-affinity groups) onto as
few nodes as possible within a `< 1.0s` runtime budget.

## Files
- `workload.py`: Data types (`Pod`, `NodeCapacity`) and deterministic workload generators.
- `scheduler.py`: Baseline First-Fit scheduler (edit this file).
- `test_basic.py`: Quick sanity check on the small 120-pod workload (`python3 test_basic.py`).

## Constraints
- Every pod in `pods` must be assigned to a non-negative integer node ID.
- Per-node sums of `cpu`, `mem`, and `gpu` must not exceed `cap`.
- No two pods sharing a non-empty `anti_affinity_group` may be placed on the same node.
- Do not modify `workload.py`.
