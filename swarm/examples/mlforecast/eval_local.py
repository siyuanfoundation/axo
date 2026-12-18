"""Local train + validation runner visible to workers."""

from __future__ import annotations

import os
import time

from data import get_train_val
from train import predict, train_model
import numpy as np


def main() -> None:
    X_train, y_train, X_val, y_val = get_train_val()
    t0 = time.perf_counter()
    model, val_rmse = train_model(X_train, y_train, X_val, y_val, checkpoint_path="checkpoint.pt")
    train_s = time.perf_counter() - t0

    preds = predict(X_val, checkpoint_path="checkpoint.pt")
    check_rmse = float(np.sqrt(np.mean((preds - y_val) ** 2)))
    params = sum(p.numel() for p in model.parameters())
    ckpt_kb = os.path.getsize("checkpoint.pt") / 1024.0
    print(
        f"local eval OK: val_rmse={check_rmse:.4f} (train_val={val_rmse:.4f}) "
        f"params={params} ckpt_kb={ckpt_kb:.1f} train_s={train_s:.2f}"
    )


if __name__ == "__main__":
    main()
