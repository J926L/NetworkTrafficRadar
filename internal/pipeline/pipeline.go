// Package pipeline 实现 抓包→解析→批量聚合 的 Channel 流水线。
package pipeline

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	pb "github.com/jiezhang/ntr/gen/proto/traffic"
	"github.com/jiezhang/ntr/internal/capture"
)

const (
	rawChanCap     = 4096 // 原始数据包 Channel 容量
	featureChanCap = 2048 // 解析特征 Channel 容量
	batchSize      = 100  // 每批最大数据包数
	batchInterval  = 100 * time.Millisecond
)

// BatchSender 接收聚合后的 PacketBatch。
type BatchSender interface {
	Send(batch *pb.PacketBatch) error
}

// Pipeline 管理 抓包→解析→批量聚合→推送 全流程。
type Pipeline struct {
	workers  int
	mu       sync.RWMutex
	sender   BatchSender

	rawCh     chan capture.RawPacket
	featureCh chan capture.PacketFeature

	batchID atomic.Int64
}

// SetSender 动态设置数据发送目标（gRPC 延迟连接）。
func (p *Pipeline) SetSender(s BatchSender) {
	p.mu.Lock()
	p.sender = s
	p.mu.Unlock()
}

// NewPipeline 创建流水线，workers 为解析 Goroutine 数量。
func NewPipeline(workers int, sender BatchSender) *Pipeline {
	if workers <= 0 {
		workers = 4
	}
	return &Pipeline{
		workers:   workers,
		sender:    sender,
		rawCh:     make(chan capture.RawPacket, rawChanCap),
		featureCh: make(chan capture.PacketFeature, featureChanCap),
	}
}

// RawChan 返回原始数据包写入通道（供 Sniffer 使用）。
func (p *Pipeline) RawChan() chan<- capture.RawPacket {
	return p.rawCh
}

// Run 启动流水线：N 个解析器 + 1 个批量聚合器。阻塞直到 ctx 取消。
func (p *Pipeline) Run(ctx context.Context) error {
	// Fan-out: 启动 N 个解析 Goroutine
	var parseWg sync.WaitGroup
	for i := range p.workers {
		parseWg.Add(1)
		go func(id int) {
			defer parseWg.Done()
			p.parseLoop(ctx, id)
		}(i)
	}

	// 等待所有解析器退出后关闭 featureCh
	go func() {
		parseWg.Wait()
		close(p.featureCh)
		slog.Info("解析 Goroutine 全部退出，featureCh 已关闭")
	}()

	// 批量聚合器（阻塞当前 Goroutine）
	return p.batchLoop(ctx)
}

// parseLoop 单个解析 Worker：从 rawCh 读取并解析到 featureCh。
func (p *Pipeline) parseLoop(ctx context.Context, id int) {
	parser := capture.NewParser()
	slog.Info("解析 Worker 启动", "worker", id)

	for {
		select {
		case <-ctx.Done():
			return
		case raw, ok := <-p.rawCh:
			if !ok {
				return
			}
			feat, ok := parser.Parse(raw)
			if !ok {
				continue
			}
			// 非阻塞写入，背压时丢弃
			select {
			case p.featureCh <- feat:
			default:
				slog.Warn("featureCh 已满，丢弃特征", "worker", id)
			}
		}
	}
}

// batchLoop 批量聚合：按时间窗口或数量打包为 PacketBatch 并推送。
func (p *Pipeline) batchLoop(ctx context.Context) error {
	ticker := time.NewTicker(batchInterval)
	defer ticker.Stop()

	buf := make([]*pb.PacketFeature, 0, batchSize)

	flush := func() {
		if len(buf) == 0 {
			return
		}
		p.mu.RLock()
		s := p.sender
		p.mu.RUnlock()
		if s == nil {
			slog.Warn("sender 未就绪，丢弃 Batch", "size", len(buf))
			buf = make([]*pb.PacketFeature, 0, batchSize)
			return
		}
		batch := &pb.PacketBatch{
			Packets: buf,
			BatchId: p.batchID.Add(1),
		}
		if err := s.Send(batch); err != nil {
			slog.Error("推送 Batch 失败", "error", err, "batchId", batch.BatchId)
		} else {
			slog.Debug("Batch 已推送", "batchId", batch.BatchId, "size", len(buf))
		}
		buf = make([]*pb.PacketFeature, 0, batchSize)
	}

	for {
		select {
		case <-ctx.Done():
			flush() // 退出前刷新残留数据
			return ctx.Err()

		case feat, ok := <-p.featureCh:
			if !ok {
				flush()
				return nil
			}
			buf = append(buf, featureToPB(feat))
			if len(buf) >= batchSize {
				flush()
			}

		case <-ticker.C:
			flush()
		}
	}
}

// featureToPB 将 capture.PacketFeature 转换为 protobuf PacketFeature。
func featureToPB(f capture.PacketFeature) *pb.PacketFeature {
	return &pb.PacketFeature{
		SrcIp:       f.SrcIP,
		DstIp:       f.DstIP,
		SrcPort:     uint32(f.SrcPort),
		DstPort:     uint32(f.DstPort),
		PacketSize:  uint32(f.PacketSize),
		TimestampNs: f.Timestamp.UnixNano(),
		Protocol:    f.Protocol,
	}
}
