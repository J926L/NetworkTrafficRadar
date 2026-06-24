"""gRPC 服务端 — 双向流式分析服务"""

from __future__ import annotations

import sys
import os
from collections import defaultdict
from concurrent import futures
from typing import Iterator

import grpc

# 将 gen 目录加入 sys.path，使 traffic_pb2_grpc.py 内的
# `import traffic_pb2` 能正确解析
_gen_dir = os.path.join(os.path.dirname(__file__), "gen")
if _gen_dir not in sys.path:
    sys.path.insert(0, _gen_dir)

from ntr_algo.gen import traffic_pb2, traffic_pb2_grpc  # noqa: E402
from ntr_algo.detector import AnomalyDetector, PacketFeature, Anomaly
from ntr_algo.miner import AssociationMiner


class TrafficAnalyzerServicer(traffic_pb2_grpc.TrafficAnalyzerServicer):
    """双向流: 持续接收 PacketBatch，持续产出 AnalysisResult"""

    def AnalyzeStream(
        self,
        request_iterator: Iterator[traffic_pb2.PacketBatch],
        context: grpc.ServicerContext,
    ) -> Iterator[traffic_pb2.AnalysisResult]:
        detector = AnomalyDetector()
        miner = AssociationMiner()

        for batch in request_iterator:
            # 转换 protobuf → Python 数据
            packets = [
                PacketFeature(
                    src_ip=p.src_ip,
                    dst_ip=p.dst_ip,
                    src_port=p.src_port,
                    dst_port=p.dst_port,
                    packet_size=p.packet_size,
                    timestamp_ns=p.timestamp_ns,
                    protocol=p.protocol,
                )
                for p in batch.packets
            ]

            # 异常检测
            anomalies = detector.detect_batch(packets)

            # 关联挖掘
            miner.add_transactions(packets)
            rules = miner.mine()

            # 构建节点状态
            nodes = self._build_nodes(packets, anomalies)

            # 组装响应
            yield traffic_pb2.AnalysisResult(
                anomalies=[
                    traffic_pb2.Anomaly(
                        src_ip=a.src_ip,
                        dst_ip=a.dst_ip,
                        score=a.score,
                        method=a.method,
                        description=a.description,
                        timestamp_ns=a.timestamp_ns,
                    )
                    for a in anomalies
                ],
                rules=[
                    traffic_pb2.AssociationRule(
                        antecedent=r.antecedent,
                        consequent=r.consequent,
                        support=r.support,
                        confidence=r.confidence,
                    )
                    for r in rules
                ],
                nodes=nodes,
                batch_id=batch.batch_id,
            )

    @staticmethod
    def _build_nodes(
        packets: list[PacketFeature],
        anomalies: list[Anomaly],
    ) -> dict[str, traffic_pb2.NodeStatus]:
        """从数据包和异常列表构建节点状态图"""
        # 统计每个 IP 的流量
        pkt_count: dict[str, int] = defaultdict(int)
        traffic_weight: dict[str, float] = defaultdict(float)
        connections: dict[str, set[str]] = defaultdict(set)

        for p in packets:
            pkt_count[p.src_ip] += 1
            pkt_count[p.dst_ip] += 1
            traffic_weight[p.src_ip] += p.packet_size
            traffic_weight[p.dst_ip] += p.packet_size
            connections[p.src_ip].add(p.dst_ip)
            connections[p.dst_ip].add(p.src_ip)

        # 异常 IP 集合
        anomalous_ips: set[str] = set()
        for a in anomalies:
            anomalous_ips.add(a.src_ip)
            anomalous_ips.add(a.dst_ip)

        nodes: dict[str, traffic_pb2.NodeStatus] = {}
        for ip in pkt_count:
            nodes[ip] = traffic_pb2.NodeStatus(
                ip=ip,
                is_anomalous=ip in anomalous_ips,
                traffic_weight=traffic_weight[ip],
                packet_count=pkt_count[ip],
                connected_ips=sorted(connections[ip]),
            )
        return nodes


def serve(port: int = 50051) -> None:
    """启动 gRPC 服务"""
    server = grpc.server(futures.ThreadPoolExecutor(max_workers=4))
    traffic_pb2_grpc.add_TrafficAnalyzerServicer_to_server(
        TrafficAnalyzerServicer(), server
    )
    server.add_insecure_port(f"[::]:{port}")
    server.start()
    print(f"Python 算法服务已启动，端口 {port}")
    server.wait_for_termination()


if __name__ == "__main__":
    serve()
