// Package main — NetworkTrafficRadar 程序入口。
package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/jiezhang/ntr/internal/bridge"
	"github.com/jiezhang/ntr/internal/pipeline"
	"github.com/jiezhang/ntr/internal/sse"
	"github.com/jiezhang/ntr/internal/web"
)

func main() {
	// 命令行参数
	addr := flag.String("addr", ":8080", "HTTP 监听地址")
	grpcAddr := flag.String("grpc-addr", "localhost:50051", "Python gRPC 服务地址")
	workers := flag.Int("workers", 4, "解析 Goroutine 数量")
	templateDir := flag.String("templates", "web/templates", "模板目录")
	flag.Parse()

	// 结构化日志
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelDebug,
	})))

	// 优雅退出
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()

	// 初始化组件
	// 1. SSE 广播器
	sseBroker := sse.NewBroker()

	// 2. 数据流水线（sender 延迟设置，gRPC 连接可能不可用）
	pipe := pipeline.NewPipeline(*workers, nil)

	// 3. 模板渲染器
	renderer, err := web.NewRenderer(*templateDir)
	if err != nil {
		slog.Error("加载模板失败", "error", err)
		os.Exit(1)
	}

	// 4. Web 处理器与服务器
	handler := web.NewHandler(renderer, sseBroker, pipe)
	server := web.NewServer(*addr, handler, sseBroker)

	slog.Info("NetworkTrafficRadar 已启动",
		"http", *addr,
		"grpc", *grpcAddr,
		"workers", *workers,
	)

	// 启动核心服务（不依赖 Python）
	g, gCtx := errgroup.WithContext(ctx)

	g.Go(func() error {
		return sseBroker.Run(gCtx)
	})

	g.Go(func() error {
		return server.Run(gCtx)
	})

	// Pipeline 在独立 goroutine 中运行，不纳入 errgroup
	// 避免因无数据源时 batchLoop 退出而取消整个服务
	go func() {
		if err := pipe.Run(gCtx); err != nil && gCtx.Err() == nil {
			slog.Warn("流水线退出", "error", err)
		}
	}()

	// gRPC 客户端 — 后台连接，不阻塞启动
	go func() {
		connectGRPC(gCtx, *grpcAddr, pipe, handler)
	}()

	if err := g.Wait(); err != nil && ctx.Err() == nil {
		slog.Error("服务异常退出", "error", err)
		os.Exit(1)
	}
	slog.Info("服务已停止")
}

// connectGRPC 后台尝试连接 Python gRPC 服务，成功后启动结果接收循环。
func connectGRPC(ctx context.Context, addr string, pipe *pipeline.Pipeline, handler *web.Handler) {
	backoff := 2 * time.Second
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		slog.Info("尝试连接 Python 分析服务", "addr", addr)
		client, err := bridge.NewClient(ctx, addr)
		if err != nil {
			slog.Warn("gRPC 连接失败，稍后重试", "error", err, "backoff", backoff)
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
			continue
		}

		// 连接成功，设置 pipeline sender
		pipe.SetSender(client)
		slog.Info("gRPC 已连接，开始接收分析结果", "addr", addr)
		backoff = 2 * time.Second // 重置退避

		// 接收循环
		for {
			select {
			case <-ctx.Done():
				client.Close()
				return
			default:
			}

			result, err := client.Recv()
			if err != nil {
				if ctx.Err() != nil {
					client.Close()
					return
				}
				slog.Warn("接收分析结果失败，重新连接", "error", err)
				client.Close()
				pipe.SetSender(nil)
				break // 跳出内循环，重新连接
			}
			handler.PublishResult(result)
		}

		// 断线后等待再重连
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
	}
}
