"""环形缓冲区 — 固定大小，O(1) 插入，numpy 批量读取"""

import numpy as np


class RingBuffer:
    """固定大小环形缓冲区，支持多特征维度"""

    def __init__(self, capacity: int, features: int = 1) -> None:
        self._capacity = capacity
        self._features = features
        self._buf: np.ndarray = np.zeros((capacity, features), dtype=np.float64)
        self._head = 0  # 下一个写入位置
        self._count = 0  # 当前元素数

    # ------ 写入 ------

    def append(self, values: np.ndarray) -> None:
        """追加一条记录，values 形状 (features,)"""
        self._buf[self._head] = values
        self._head = (self._head + 1) % self._capacity
        if self._count < self._capacity:
            self._count += 1

    def append_batch(self, batch: np.ndarray) -> None:
        """批量追加，batch 形状 (n, features)"""
        n = batch.shape[0]
        if n >= self._capacity:
            # 超出容量，只保留最后 capacity 条
            self._buf[:] = batch[-self._capacity:]
            self._head = 0
            self._count = self._capacity
            return

        end = self._head + n
        if end <= self._capacity:
            self._buf[self._head:end] = batch
        else:
            first = self._capacity - self._head
            self._buf[self._head:] = batch[:first]
            self._buf[:n - first] = batch[first:]
        self._head = end % self._capacity
        self._count = min(self._count + n, self._capacity)

    # ------ 读取 ------

    def get_window(self) -> np.ndarray:
        """返回按写入顺序排列的窗口数据，形状 (count, features)"""
        if self._count < self._capacity:
            return self._buf[:self._count].copy()
        # 已满，从 head 开始绕一圈
        return np.concatenate(
            [self._buf[self._head:], self._buf[:self._head]]
        )

    @property
    def count(self) -> int:
        return self._count

    @property
    def is_full(self) -> bool:
        return self._count >= self._capacity

    @property
    def capacity(self) -> int:
        return self._capacity
