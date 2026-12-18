"""Baseline PyTorch training loop and checkpointed inference.

Edit this file to tune optimizer, learning rate, LR schedule, batch size,
loss function, weight decay, regularization, or fine-tuning from a previous
round's `checkpoint.pt`.
"""

from __future__ import annotations

import os
from typing import Any

import numpy as np
import torch
from torch import nn
from torch.utils.data import DataLoader, TensorDataset

from model import ForecastNet, extract_features


def train_model(
    X_train: np.ndarray,
    y_train: np.ndarray,
    X_val: np.ndarray,
    y_val: np.ndarray,
    checkpoint_path: str = "checkpoint.pt",
    resume_from: str | None = None,
) -> tuple[nn.Module, float]:
    """Train ForecastNet, save checkpoint_path, and return (model, val_rmse)."""
    torch.manual_seed(0)
    np.random.seed(0)

    F_train = extract_features(X_train)
    F_val = extract_features(X_val)

    mean = F_train.mean(axis=0, keepdims=True)
    std = F_train.std(axis=0, keepdims=True) + 1e-6
    F_train_n = (F_train - mean) / std
    F_val_n = (F_val - mean) / std

    model = ForecastNet(in_dim=F_train_n.shape[1], hidden_dim=32)
    if resume_from and os.path.exists(resume_from):
        ckpt = torch.load(resume_from, map_location="cpu", weights_only=False)
        model.load_state_dict(ckpt["model_state_dict"])

    ds = TensorDataset(
        torch.from_numpy(F_train_n.astype(np.float32)),
        torch.from_numpy(y_train.astype(np.float32)),
    )
    loader = DataLoader(ds, batch_size=256, shuffle=True)

    optimizer = torch.optim.SGD(model.parameters(), lr=1e-3)
    loss_fn = nn.MSELoss()

    model.train()
    for _ in range(25):
        for xb, yb in loader:
            optimizer.zero_grad()
            pred = model(xb)
            loss = loss_fn(pred, yb)
            loss.backward()
            optimizer.step()

    model.eval()
    with torch.no_grad():
        val_pred = model(torch.from_numpy(F_val_n.astype(np.float32))).numpy()
    val_rmse = float(np.sqrt(np.mean((val_pred - y_val) ** 2)))

    payload: dict[str, Any] = {
        "model_state_dict": model.state_dict(),
        "in_dim": F_train_n.shape[1],
        "hidden_dim": 32,
        "mean": mean.astype(np.float32),
        "std": std.astype(np.float32),
        "val_rmse": val_rmse,
    }
    torch.save(payload, checkpoint_path)
    return model, val_rmse


def predict(X: np.ndarray, checkpoint_path: str = "checkpoint.pt") -> np.ndarray:
    """Load checkpoint_path and return 1D float32 predictions for raw X."""
    ckpt = torch.load(checkpoint_path, map_location="cpu", weights_only=False)
    F = extract_features(X)
    F_n = (F - ckpt["mean"]) / ckpt["std"]

    model = ForecastNet(in_dim=int(ckpt["in_dim"]), hidden_dim=int(ckpt.get("hidden_dim", 32)))
    model.load_state_dict(ckpt["model_state_dict"])
    model.eval()
    with torch.no_grad():
        preds = model(torch.from_numpy(F_n.astype(np.float32))).numpy()
    return np.asarray(preds, dtype=np.float32).reshape(-1)
