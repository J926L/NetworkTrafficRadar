"""异常检测器 — ZScore + IsolationForest 组合检测"""

from __future__ import annotations

import math
import threading
import time
from dataclasses import dataclass, field

import numpy as np
from sklearn.ensemble import IsolationForest

from ntr_algo.buffer import RingBuffer


# ────────────────────────────── 数据结构 ──────────────────────────────

@dataclass
class PacketFeature:
    """从 protobuf PacketFeature 解析出的 Python 侧数据"""
    src_ip: str = ""
    dst_ip: str = ""
    src_port: int = 0
    dst_port: int = 0
    packet_size: int = 0
    timestamp_ns: int = 0
    protocol: str = ""


@dataclass
class Anomaly:
    """检测到的异常"""
    src_ip: str = ""
    dst_ip: str = ""
    score: float = 0.0
    method: str = ""
    description: str = ""
    timestamp_ns: int = 0


# ────────────────────────────── ZScore 检测 ──────────────────────────────

class ZScoreDetector:
    """基于 Welford 在线算法的 Z-Score 异常检测"""

    def __init__(self, window: int = 1000, threshold: float = 3.0) -> None:
        self._threshold = threshold
        self._window = window
        # Welford 状态
        self._n = 0
        self._mean = 0.0
        self._m2 = 0.0
        # 滑动窗口用环形缓冲区追踪旧值
        self._buf: list[float] = []
        self._buf_idx = 0

    def detect(self, packet_size: float, timestamp: float) -> tuple[float, bool]:
        """返回 (z_score, is_anomaly)"""
        _ = timestamp  # 保留，供后续扩展

        # 窗口未满时直接增量
        if self._n < self._window:
            self._n += 1
            delta = packet_size - self._mean
            self._mean += delta / self._n
            self._m2 += delta * (packet_size - self._mean)
            self._buf.append(packet_size)
        else:
            # 滑出最旧值，滑入新值
            old = self._buf[self._buf_idx]
            self._buf[self._buf_idx] = packet_size
            self._buf_idx = (self._buf_idx + 1) % self._window

            old_mean = self._mean
            self._mean += (packet_size - old) / self._n
            self._m2 += (packet_size - old) * (
                (packet_size - self._mean) + (old - old_mean)
            )

        if self._n < 2:
            return 0.0, False

        variance = self._m2 / self._n
        std = math.sqrt(max(variance, 1e-12))
        z = (packet_size - self._mean) / std
        return z, abs(z) > self._threshold


# ────────────────────────────── IForest 检测 ──────────────────────────────

class IForestDetector:
    """基于 IsolationForest 的异常检测，后台线程重训练"""

    FEATURES = 3  # [packet_size, port, time_interval]
    RETRAIN_SAMPLES = 2000
    RETRAIN_INTERVAL = 30.0  # 秒

    def __init__(
        self,
        buffer_size: int = 5000,
        n_estimators: int = 100,
        max_samples: int = 256,
        contamination: float = 0.05,
    ) -> None:
        self._ring = RingBuffer(capacity=buffer_size, features=self.FEATURES)
        self._n_estimators = n_estimators
        self._max_samples = max_samples
        self._contamination = contamination

        self._model: IsolationForest | None = None
        self._model_lock = threading.Lock()
        self._samples_since_train = 0
        self._last_train_time = 0.0
        self._training = False
        self._prev_ts: float = 0.0

    def detect(self, features: np.ndarray) -> tuple[float, bool]:
        """
        features: [packet_size, port, timestamp_ns]
        返回 (anomaly_score, is_anomaly)
        """
        # 计算时间间隔
        ts = features[2]
        interval = (ts - self._prev_ts) if self._prev_ts > 0 else 0.0
        self._prev_ts = ts
        row = np.array([features[0], features[1], interval])

        self._ring.append(row)
        self._samples_since_train += 1

        # 检查是否需要重训练
        now = time.monotonic()
        need = (
            self._samples_since_train >= self.RETRAIN_SAMPLES
            or (now - self._last_train_time) >= self.RETRAIN_INTERVAL
        )
        if need and not self._training and self._ring.count >= self._max_samples:
            self._trigger_retrain()

        # 用现有模型预测
        with self._model_lock:
            if self._model is None:
                return 0.0, False
            score: float = float(
                self._model.score_samples(row.reshape(1, -1))[0]
            )
            pred: int = int(self._model.predict(row.reshape(1, -1))[0])
        return score, pred == -1

    def _trigger_retrain(self) -> None:
        """后台线程重训练模型"""
        data = self._ring.get_window().copy()
        self._training = True
        self._samples_since_train = 0
        self._last_train_time = time.monotonic()

        def _train() -> None:
            try:
                model = IsolationForest(
                    n_estimators=self._n_estimators,
                    max_samples=min(self._max_samples, len(data)),
                    contamination=self._contamination,
                    random_state=42,
                )
                model.fit(data)
                with self._model_lock:
                    self._model = model
            finally:
                self._training = False

        t = threading.Thread(target=_train, daemon=True)
        t.start()


# ────────────────────────────── 组合检测器 ──────────────────────────────

class AnomalyDetector:
    """组合 ZScore + IForest 的统一检测接口"""

    def __init__(self) -> None:
        self._zscore = ZScoreDetector()
        self._iforest = IForestDetector()

    def detect_batch(self, packets: list[PacketFeature]) -> list[Anomaly]:
        """对一批数据包进行异常检测，返回异常列表"""
        anomalies: list[Anomaly] = []

        for pkt in packets:
            ts = pkt.timestamp_ns / 1e9

            # ZScore 检测
            z_score, z_anomaly = self._zscore.detect(
                float(pkt.packet_size), ts
            )
            if z_anomaly:
                anomalies.append(Anomaly(
                    src_ip=pkt.src_ip,
                    dst_ip=pkt.dst_ip,
                    score=z_score,
                    method="zscore",
                    description=f"Z-Score={z_score:.2f} 超出阈值",
                    timestamp_ns=pkt.timestamp_ns,
                ))

            # IForest 检测
            feats = np.array(
                [float(pkt.packet_size), float(pkt.dst_port), float(pkt.timestamp_ns)],
                dtype=np.float64,
            )
            if_score, if_anomaly = self._iforest.detect(feats)
            if if_anomaly:
                anomalies.append(Anomaly(
                    src_ip=pkt.src_ip,
                    dst_ip=pkt.dst_ip,
                    score=if_score,
                    method="iforest",
                    description=f"IForest score={if_score:.4f}",
                    timestamp_ns=pkt.timestamp_ns,
                ))

        return anomalies
