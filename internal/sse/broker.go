// Package sse 实现 Server-Sent Events 事件广播。
package sse

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"
)

const heartbeatInterval = 15 * time.Second

// Event 表示一个 SSE 事件。
type Event struct {
	Name string // event 名称
	Data string // 数据负载
}

// Broker 管理所有 SSE 客户端，广播事件。
type Broker struct {
	clients    map[chan Event]struct{}
	register   chan chan Event
	unregister chan chan Event
	publish    chan Event
}

// NewBroker 创建 SSE 广播器。
func NewBroker() *Broker {
	return &Broker{
		clients:    make(map[chan Event]struct{}),
		register:   make(chan chan Event),
		unregister: make(chan chan Event),
		publish:    make(chan Event, 256),
	}
}

// Run 启动主循环，处理注册/注销/广播。阻塞直到 ctx 关闭。
func (b *Broker) Run(ctx context.Context) error {
	heartbeat := time.NewTicker(heartbeatInterval)
	defer heartbeat.Stop()

	for {
		select {
		case <-ctx.Done():
			// 关闭所有客户端 Channel
			for ch := range b.clients {
				close(ch)
			}
			return ctx.Err()

		case ch := <-b.register:
			b.clients[ch] = struct{}{}
			slog.Info("SSE 客户端已注册", "total", len(b.clients))

		case ch := <-b.unregister:
			if _, ok := b.clients[ch]; ok {
				delete(b.clients, ch)
				close(ch)
				slog.Info("SSE 客户端已注销", "total", len(b.clients))
			}

		case evt := <-b.publish:
			for ch := range b.clients {
				select {
				case ch <- evt:
				default:
					// 慢客户端，清理
					delete(b.clients, ch)
					close(ch)
					slog.Warn("SSE 慢客户端已移除")
				}
			}

		case <-heartbeat.C:
			for ch := range b.clients {
				select {
				case ch <- Event{}:
				default:
					delete(b.clients, ch)
					close(ch)
				}
			}
		}
	}
}

// Publish 广播事件到所有客户端。
func (b *Broker) Publish(evt Event) {
	select {
	case b.publish <- evt:
	default:
		slog.Warn("SSE publish Channel 已满，事件丢弃")
	}
}

// ServeHTTP 实现 http.Handler，作为 SSE 端点。
func (b *Broker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming not supported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("Access-Control-Allow-Origin", "*")

	ch := make(chan Event, 64)
	b.register <- ch

	// 客户端断开时自动清理
	defer func() {
		b.unregister <- ch
	}()

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return

		case evt, ok := <-ch:
			if !ok {
				return
			}
			// 空事件作为心跳
			if evt.Name == "" && evt.Data == "" {
				fmt.Fprint(w, ":keepalive\n\n")
			} else {
				fmt.Fprintf(w, "event: %s\ndata: %s\n\n", evt.Name, evt.Data)
			}
			flusher.Flush()
		}
	}
}
