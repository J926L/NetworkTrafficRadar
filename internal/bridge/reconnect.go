package bridge

import (
	"context"
	"log/slog"
	"math"
	"sync"
	"time"

	pb "github.com/jiezhang/ntr/gen/proto/traffic"
	"google.golang.org/grpc/connectivity"
)

const (
	initialBackoff = 1 * time.Second
	maxBackoff     = 30 * time.Second
	backoffFactor  = 2.0
)

// ReconnectClient 包装 Client，添加自动重连逻辑。
type ReconnectClient struct {
	mu     sync.RWMutex
	client *Client
	addr   string
	ctx    context.Context
}

// NewReconnectClient 创建带重连的 gRPC 客户端。
func NewReconnectClient(ctx context.Context, addr string) (*ReconnectClient, error) {
	client, err := NewClient(ctx, addr)
	if err != nil {
		return nil, err
	}
	rc := &ReconnectClient{
		client: client,
		addr:   addr,
		ctx:    ctx,
	}
	go rc.watchState()
	return rc, nil
}

// Send 发送 Batch，连接断开时自动重连。
func (rc *ReconnectClient) Send(batch *pb.PacketBatch) error {
	rc.mu.RLock()
	c := rc.client
	rc.mu.RUnlock()

	if c == nil {
		return rc.reconnectAndSend(batch)
	}
	if err := c.Send(batch); err != nil {
		slog.Warn("Send 失败，尝试重连", "error", err)
		return rc.reconnectAndSend(batch)
	}
	return nil
}

// Recv 接收分析结果。
func (rc *ReconnectClient) Recv() (*pb.AnalysisResult, error) {
	rc.mu.RLock()
	c := rc.client
	rc.mu.RUnlock()

	if c == nil {
		if err := rc.reconnect(); err != nil {
			return nil, err
		}
		rc.mu.RLock()
		c = rc.client
		rc.mu.RUnlock()
	}
	return c.Recv()
}

// Close 关闭客户端。
func (rc *ReconnectClient) Close() error {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	if rc.client != nil {
		return rc.client.Close()
	}
	return nil
}

// reconnectAndSend 重连后重新发送。
func (rc *ReconnectClient) reconnectAndSend(batch *pb.PacketBatch) error {
	if err := rc.reconnect(); err != nil {
		return err
	}
	rc.mu.RLock()
	defer rc.mu.RUnlock()
	return rc.client.Send(batch)
}

// reconnect 指数退避重连。
func (rc *ReconnectClient) reconnect() error {
	rc.mu.Lock()
	defer rc.mu.Unlock()

	// 关闭旧连接
	if rc.client != nil {
		rc.client.Close()
		rc.client = nil
	}

	backoff := initialBackoff
	for attempt := 0; ; attempt++ {
		select {
		case <-rc.ctx.Done():
			return rc.ctx.Err()
		default:
		}

		slog.Info("尝试重连 gRPC", "addr", rc.addr, "attempt", attempt+1, "backoff", backoff)
		client, err := NewClient(rc.ctx, rc.addr)
		if err == nil {
			rc.client = client
			slog.Info("gRPC 重连成功", "addr", rc.addr)
			return nil
		}

		slog.Warn("gRPC 重连失败", "error", err, "nextBackoff", backoff)
		select {
		case <-rc.ctx.Done():
			return rc.ctx.Err()
		case <-time.After(backoff):
		}
		backoff = time.Duration(math.Min(float64(backoff)*backoffFactor, float64(maxBackoff)))
	}
}

// watchState 监听 gRPC 连接状态变化，断线时触发重连。
func (rc *ReconnectClient) watchState() {
	for {
		rc.mu.RLock()
		c := rc.client
		rc.mu.RUnlock()

		if c == nil || c.Conn() == nil {
			select {
			case <-rc.ctx.Done():
				return
			case <-time.After(initialBackoff):
				continue
			}
		}

		conn := c.Conn()
		state := conn.GetState()

		if state == connectivity.TransientFailure || state == connectivity.Shutdown {
			slog.Warn("检测到连接断开", "state", state)
			if err := rc.reconnect(); err != nil {
				slog.Error("状态监听重连失败", "error", err)
				return
			}
			continue
		}

		// 等待状态变化
		if !conn.WaitForStateChange(rc.ctx, state) {
			return // ctx 已取消
		}
	}
}
