"""Deterministic synthetic cluster telemetry dataset for P99 latency forecasting."""

from __future__ import annotations

import numpy as np

FEATURE_NAMES = [
    "hour",            # 0..24 continuous hour of day (cyclical)
    "day_of_week",     # 0..7 continuous day of week (cyclical + weekend regime)
    "rps",             # requests/sec (heavy-tailed log-normal)
    "cpu_util",        # 0.05..0.99
    "mem_util",        # 0.10..0.98
    "queue_depth",     # 0..200 (skewed)
    "cache_hit_rate",  # 0.30..0.99
    "gc_pause_ms",     # 0..80 (heavy-tailed)
    "net_rx_mbps",     # 10..2000
    "net_tx_mbps",     # 10..2000
    "replica_count",   # integer 2..32
    "region_id",       # integer 0..5 (categorical)
]

NUM_FEATURES = len(FEATURE_NAMES)
NOISE_STD = 0.08


def generate_split(num_samples: int, seed: int) -> tuple[np.ndarray, np.ndarray]:
    """Generate (X, y) for cluster P99 tail-latency forecasting.

    Target `y` is normalized log-latency (roughly in [-2.5, 4.5]) with rich
    non-linear feature interactions, cyclical traffic patterns, per-region
    effects, and irreducible Gaussian noise (std = 0.08).
    """
    rng = np.random.default_rng(seed)

    hour = rng.uniform(0.0, 24.0, size=num_samples)
    dow = rng.uniform(0.0, 7.0, size=num_samples)
    is_weekend = (dow >= 5.0).astype(np.float64)

    diurnal = 0.55 * np.sin(2.0 * np.pi * (hour - 9.0) / 24.0) + 0.25 * np.cos(
        4.0 * np.pi * hour / 24.0
    )
    rps = np.exp(rng.normal(5.8 + 0.45 * diurnal - 0.35 * is_weekend, 0.55, size=num_samples))
    rps = np.clip(rps, 20.0, 8000.0)

    replica_count = rng.integers(2, 33, size=num_samples).astype(np.float64)
    load_per_rep = rps / replica_count

    cpu_util = np.clip(
        0.18 + 0.55 * (1.0 - np.exp(-load_per_rep / 120.0)) + rng.normal(0.0, 0.08, size=num_samples),
        0.05,
        0.99,
    )
    mem_util = np.clip(rng.beta(3.2, 2.2, size=num_samples), 0.10, 0.98)
    queue_depth = np.clip(
        rng.exponential(scale=8.0 + 35.0 * np.maximum(0.0, cpu_util - 0.60) ** 2, size=num_samples),
        0.0,
        250.0,
    )
    cache_hit = np.clip(rng.beta(6.0, 1.8, size=num_samples), 0.30, 0.995)
    gc_pause = np.clip(rng.lognormal(mean=1.4 + 1.5 * (mem_util ** 2), sigma=0.6, size=num_samples), 0.5, 120.0)
    net_rx = np.clip(rng.lognormal(mean=5.2 + 0.2 * diurnal, sigma=0.7, size=num_samples), 10.0, 2500.0)
    net_tx = np.clip(net_rx * rng.lognormal(mean=0.0, sigma=0.45, size=num_samples), 10.0, 2500.0)
    region_id = rng.integers(0, 6, size=num_samples).astype(np.float64)

    X = np.column_stack(
        [
            hour,
            dow,
            rps,
            cpu_util,
            mem_util,
            queue_depth,
            cache_hit,
            gc_pause,
            net_rx,
            net_tx,
            replica_count,
            region_id,
        ]
    ).astype(np.float32)

    # Non-linear ground-truth latency response (normalized log-ms scale).
    region_bias = np.array([-0.45, 0.30, -0.15, 0.65, 0.10, -0.55])[region_id.astype(int)]
    region_cache_sens = np.array([1.2, 0.7, 1.5, 0.9, 1.8, 0.6])[region_id.astype(int)]

    y = (
        0.75 * np.log1p(load_per_rep / 25.0)
        + 1.35 * (cpu_util ** 3) * np.log1p(queue_depth) / 3.0
        + 0.65 * (mem_util ** 2) * np.log1p(gc_pause) / 2.5
        + region_bias
        + region_cache_sens * ((1.0 - cache_hit) ** 1.4) * (1.0 + 0.4 * np.log1p(rps / 500.0))
        + 0.35 * np.sin(2.0 * np.pi * hour / 24.0) * (1.0 - 0.5 * is_weekend)
        + 0.22 * np.cos(2.0 * np.pi * dow / 7.0)
        + 0.30 * np.abs(np.log((net_tx + 10.0) / (net_rx + 10.0)))
        - 0.25 * (cache_hit * (1.0 - cpu_util))
        + rng.normal(0.0, NOISE_STD, size=num_samples)
    ).astype(np.float32)

    return X, y


def get_train_val() -> tuple[np.ndarray, np.ndarray, np.ndarray, np.ndarray]:
    """Return (X_train, y_train, X_val, y_val) visible to workers."""
    X_train, y_train = generate_split(3000, seed=42)
    X_val, y_val = generate_split(1000, seed=43)
    return X_train, y_train, X_val, y_val
