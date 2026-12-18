# mlforecast — Cluster Tail-Latency Forecasting (PyTorch CPU)

Optimize `model.py` and `train.py` to minimize **P99 tail-latency RMSE** on a
multi-feature cluster telemetry dataset, saving the trained PyTorch checkpoint
to `checkpoint.pt`.

## Files
- `data.py`: Deterministic cluster telemetry generator (`get_train_val()`). **Do not modify.**
- `model.py`: Feature extraction (`extract_features`) and PyTorch `nn.Module` (`ForecastNet`).
- `train.py`: Training loop (`train_model`, supporting optional resume/fine-tuning from `checkpoint.pt`) and inference (`predict`).
- `eval_local.py`: Local train + validation check (`python3 eval_local.py`).

## Exploration Axes
- **Features (`model.py`)**: Cyclical encodings (`sin`/`cos` of `hour` and `day_of_week`), log transforms (`log1p` on skewed `rps`, `queue_depth`, `gc_pause_ms`), domain interactions (`rps / replica_count`, `cpu_util * queue_depth`, `mem_util^2 * log1p(gc_pause_ms)`, network ratios), one-hot or learned embeddings for `region_id`, and input standardization.
- **Architecture (`model.py`)**: Model depth/width, residual skip connections, LayerNorm/BatchNorm, activations (`SiLU`/`GELU`/`Mish`), Dropout, or lightweight ensembles.
- **Optimization (`train.py`)**: Optimizer (`AdamW`, `SGD`+momentum, `RAdam`), learning rate, LR schedule (`CosineAnnealingLR`, `OneCycleLR`, warmup), batch size, loss function (`MSELoss`, `HuberLoss`), weight decay, gradient clipping, SWA/EMA, and fine-tuning from a previous round's `checkpoint.pt`.

## Constraints
- Do not modify `data.py`.
- `predict(X, checkpoint_path="checkpoint.pt")` must load `checkpoint.pt` and return a 1D `numpy.ndarray` of shape `(len(X),)` with finite floats.
- Keep `checkpoint.pt` under `5 MB`, training fast (`<= 15s` on CPU, e.g. `<= 80` epochs; limit exploration to 2–3 focused experiments per worker), and inference on 3,000 rows under `2.0s` on CPU.
