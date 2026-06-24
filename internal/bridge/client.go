// Package bridge 封装与 Python 分析服务的 gRPC 双向流通信。
package bridge

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	pb "github.com/jiezhang/ntr/gen/proto/traffic"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/keepalive"
)

// Client 封装 gRPC 双向流客户端。
type Client struct {
	conn   *grpc.ClientConn
	stream pb.TrafficAnalyzer_AnalyzeStreamClient
	addr   string
}

// NewClient 创建 gRPC 客户端并建立双向流。
func NewClient(ctx context.Context, addr string) (*Client, error) {
	conn, err := grpc.NewClient(
		addr,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithKeepaliveParams(keepalive.ClientParameters{
			Time:                60 * time.Second,
			Timeout:             10 * time.Second,
			PermitWithoutStream: true,
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("创建 gRPC 连接失败: %w", err)
	}

	client := pb.NewTrafficAnalyzerClient(conn)
	stream, err := client.AnalyzeStream(ctx)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("建立双向流失败: %w", err)
	}

	slog.Info("gRPC 客户端已连接", "addr", addr)
	return &Client{conn: conn, stream: stream, addr: addr}, nil
}

// Send 发送 PacketBatch 到分析服务。
func (c *Client) Send(batch *pb.PacketBatch) error {
	return c.stream.Send(batch)
}

// Recv 接收分析结果。
func (c *Client) Recv() (*pb.AnalysisResult, error) {
	return c.stream.Recv()
}

// Close 关闭流和连接。
func (c *Client) Close() error {
	if c.stream != nil {
		if err := c.stream.CloseSend(); err != nil {
			slog.Warn("关闭 gRPC 流失败", "error", err)
		}
	}
	if c.conn != nil {
		return c.conn.Close()
	}
	return nil
}

// Conn 返回底层 gRPC 连接（供重连模块使用）。
func (c *Client) Conn() *grpc.ClientConn {
	return c.conn
}

// Addr 返回服务器地址。
func (c *Client) Addr() string {
	return c.addr
}
