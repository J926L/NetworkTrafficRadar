package web

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/jiezhang/ntr/internal/sse"
)

// Server HTTP 服务器
type Server struct {
	addr    string
	handler *Handler
	broker  *sse.Broker
	srv     *http.Server
}

// NewServer 创建 HTTP 服务器
func NewServer(addr string, handler *Handler, broker *sse.Broker) *Server {
	mux := http.NewServeMux()

	// 路由注册
	mux.HandleFunc("GET /{$}", handler.HandleIndex())
	mux.HandleFunc("GET /api/devices", handler.HandleDevices())
	mux.HandleFunc("POST /api/capture/start", handler.HandleStartCapture())
	mux.HandleFunc("POST /api/capture/stop", handler.HandleStopCapture())
	mux.Handle("GET /events", broker)
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(http.Dir("web/static"))))

	return &Server{
		addr:    addr,
		handler: handler,
		broker:  broker,
		srv: &http.Server{
			Addr:              addr,
			Handler:           mux,
			ReadHeaderTimeout: 10 * time.Second,
		},
	}
}

// Run 启动 HTTP 服务器，ctx 取消时 graceful shutdown。
func (s *Server) Run(ctx context.Context) error {
	// 监听 ctx 取消
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		slog.Info("HTTP 服务器正在关闭...")
		if err := s.srv.Shutdown(shutCtx); err != nil {
			slog.Error("HTTP shutdown 失败", "error", err)
		}
	}()

	slog.Info("HTTP 服务器已启动", "addr", s.addr)
	if err := s.srv.ListenAndServe(); err != http.ErrServerClosed {
		return err
	}
	return nil
}
