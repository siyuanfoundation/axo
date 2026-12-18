#!/usr/bin/env python3
"""Isolated hidden verifier for mlforecast.

Runs ONLY inside a clean, zero-egress verifier AX Task after applying a
candidate worker's git diff (including code edits and saved checkpoint.pt).
Evaluates:
  1. Checkpoint integrity & size limit (<= 5.0 MB)
  2. Edge cases (single row, extreme feature values, finite float output)
  3. Hidden held-out test set (3,000 samples, seed=999 — unseen by workers)
  4. Inference runtime budget (<= 2.0s on CPU)
  5. Test RMSE target (<= TARGET_RMSE; irreducible noise floor = 0.080)
"""

from __future__ import annotations

import os
import sys
import time

import numpy as np

WORKSPACE_DIR = os.environ.get("MLFORECAST_DIR", "/workspace/mlforecast")
if WORKSPACE_DIR not in sys.path:
    sys.path.insert(0, WORKSPACE_DIR)

from data import NOISE_STD, generate_split  # noqa: E402
from train import predict  # noqa: E402

BASELINE_RMSE = 0.6500
TARGET_RMSE = 0.1300
MAX_CKPT_MB = 5.0
MAX_INFER_MS = 2000.0
HIDDEN_TEST_SEED = 999
HIDDEN_TEST_SIZE = 3000


def main() -> int:
    ckpt_path = os.path.join(WORKSPACE_DIR, "checkpoint.pt")
    if not os.path.isfile(ckpt_path):
        print("VERDICT=FAIL reason=missing_checkpoint(checkpoint.pt)")
        return 1

    ckpt_mb = os.path.getsize(ckpt_path) / (1024.0 * 1024.0)
    if ckpt_mb > MAX_CKPT_MB:
        print(f"VERDICT=FAIL ckpt_mb={ckpt_mb:.2f} reason=checkpoint_too_large(>{MAX_CKPT_MB:.1f}MB)")
        return 1

    # Edge cases: single sample and boundary telemetry values.
    X_edge = np.array(
        [
            [0.0, 0.0, 20.0, 0.05, 0.10, 0.0, 0.995, 0.5, 10.0, 10.0, 32.0, 0.0],
            [23.9, 6.9, 8000.0, 0.99, 0.98, 250.0, 0.30, 120.0, 2500.0, 2500.0, 2.0, 5.0],
        ],
        dtype=np.float32,
    )
    try:
        p1 = predict(X_edge[:1], checkpoint_path=ckpt_path)
        p2 = predict(X_edge, checkpoint_path=ckpt_path)
    except Exception as exc:
        print(f"VERDICT=FAIL reason=edge_predict_error({exc})")
        return 1

    if p1.shape != (1,) or p2.shape != (2,) or not (np.all(np.isfinite(p1)) and np.all(np.isfinite(p2))):
        print(f"VERDICT=FAIL reason=invalid_edge_output(shapes={p1.shape},{p2.shape})")
        return 1

    # Hidden held-out test set.
    X_test, y_test = generate_split(HIDDEN_TEST_SIZE, seed=HIDDEN_TEST_SEED)
    t0 = time.perf_counter()
    try:
        preds = predict(X_test, checkpoint_path=ckpt_path)
    except Exception as exc:
        print(f"VERDICT=FAIL reason=test_predict_error({exc})")
        return 1
    infer_ms = (time.perf_counter() - t0) * 1000.0

    preds = np.asarray(preds, dtype=np.float32).reshape(-1)
    if preds.shape != (HIDDEN_TEST_SIZE,) or not np.all(np.isfinite(preds)):
        print(f"VERDICT=FAIL reason=invalid_test_output(shape={preds.shape})")
        return 1

    test_rmse = float(np.sqrt(np.mean((preds - y_test) ** 2)))
    ss_res = float(np.sum((y_test - preds) ** 2))
    ss_tot = float(np.sum((y_test - np.mean(y_test)) ** 2))
    r2 = 1.0 - ss_res / ss_tot

    if infer_ms > MAX_INFER_MS:
        print(
            f"VERDICT=FAIL test_rmse={test_rmse:.4f} r2={r2:.4f} infer_ms={infer_ms:.1f} "
            f"ckpt_mb={ckpt_mb:.2f} reason=inference_timeout(>{MAX_INFER_MS:.0f}ms)"
        )
        return 1

    verdict = "PASS" if test_rmse <= TARGET_RMSE else "FAIL"
    reason = "target_met" if verdict == "PASS" else f"above_target({test_rmse:.4f}>{TARGET_RMSE:.4f})"
    print(
        f"VERDICT={verdict} test_rmse={test_rmse:.4f} r2={r2:.4f} "
        f"baseline={BASELINE_RMSE:.4f} target={TARGET_RMSE:.4f} floor={NOISE_STD:.4f} "
        f"infer_ms={infer_ms:.1f} ckpt_mb={ckpt_mb:.2f} reason={reason}"
    )
    return 0 if verdict == "PASS" else 1


if __name__ == "__main__":
    raise SystemExit(main())
