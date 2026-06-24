"""Apriori 关联规则挖掘器 — 基于滑动窗口的事务集"""

from __future__ import annotations

from collections import deque
from dataclasses import dataclass

import pandas as pd
from mlxtend.frequent_patterns import apriori, association_rules
from mlxtend.preprocessing import TransactionEncoder


@dataclass
class AssociationRule:
    """挖掘出的关联规则"""
    antecedent: list[str]
    consequent: list[str]
    support: float
    confidence: float


@dataclass
class PacketFeatureLight:
    """轻量数据包特征，用于事务提取"""
    src_ip: str
    dst_ip: str
    dst_port: int
    protocol: str


class AssociationMiner:
    """基于滑动窗口的 Apriori 关联规则挖掘器"""

    def __init__(
        self,
        min_support: float = 0.1,
        min_confidence: float = 0.5,
        window_size: int = 10,
    ) -> None:
        self._min_support = min_support
        self._min_confidence = min_confidence
        # 保留最近 N 个时间窗口的事务集
        self._transactions: deque[list[str]] = deque(maxlen=window_size)

    def add_transactions(self, packets: list[object]) -> None:
        """从数据包列表提取通信对作为事务项集

        每个包生成一条事务，包含:
        - src→dst 通信对
        - 目标端口
        - 协议
        """
        for pkt in packets:
            items: list[str] = []
            src_ip = getattr(pkt, "src_ip", "")
            dst_ip = getattr(pkt, "dst_ip", "")
            dst_port = getattr(pkt, "dst_port", 0)
            protocol = getattr(pkt, "protocol", "")

            if src_ip and dst_ip:
                items.append(f"pair:{src_ip}->{dst_ip}")
            if dst_port:
                items.append(f"port:{dst_port}")
            if protocol:
                items.append(f"proto:{protocol}")
            if src_ip:
                items.append(f"src:{src_ip}")
            if dst_ip:
                items.append(f"dst:{dst_ip}")

            if items:
                self._transactions.append(items)

    def mine(self) -> list[AssociationRule]:
        """执行 Apriori 挖掘，返回关联规则列表"""
        if len(self._transactions) < 3:
            return []

        # 编码事务集为布尔矩阵
        te = TransactionEncoder()
        te_array = te.fit(list(self._transactions)).transform(
            list(self._transactions)
        )
        df = pd.DataFrame(te_array, columns=te.columns_)

        # 挖掘频繁项集
        freq = apriori(df, min_support=self._min_support, use_colnames=True)
        if freq.empty:
            return []

        # 生成关联规则
        try:
            rules_df = association_rules(
                freq, metric="confidence", min_threshold=self._min_confidence
            )
        except ValueError:
            return []

        result: list[AssociationRule] = []
        for _, row in rules_df.iterrows():
            result.append(AssociationRule(
                antecedent=sorted(row["antecedents"]),
                consequent=sorted(row["consequents"]),
                support=float(row["support"]),
                confidence=float(row["confidence"]),
            ))
        return result
