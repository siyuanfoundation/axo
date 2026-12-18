"""Baseline feature extraction and PyTorch model for cluster latency forecasting.

Edit this file to explore feature engineering (cyclical encodings, log transforms,
domain interactions, region encodings) and model architectures (depth, width,
residual connections, normalization, activations, dropout).
"""

from __future__ import annotations

import numpy as np
import torch
from torch import nn


def extract_features(X: np.ndarray) -> np.ndarray:
    """Transform raw 12-feature telemetry matrix into model input features."""
    return np.asarray(X, dtype=np.float32)


class ForecastNet(nn.Module):
    """Baseline single-hidden-layer MLP."""

    def __init__(self, in_dim: int, hidden_dim: int = 32) -> None:
        super().__init__()
        self.net = nn.Sequential(
            nn.Linear(in_dim, hidden_dim),
            nn.ReLU(),
            nn.Linear(hidden_dim, 1),
        )

    def forward(self, x: torch.Tensor) -> torch.Tensor:
        return self.net(x).squeeze(-1)
