package web

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	pb "github.com/jiezhang/ntr/gen/proto/traffic"
	"github.com/jiezhang/ntr/internal/capture"
	"github.com/jiezhang/ntr/internal/pipeline"
	"github.com/jiezhang/ntr/internal/sse"
)

// CaptureState 抓包状态
type CaptureState struct {
	mu       sync.Mutex
	cancel   context.CancelFunc
	running  bool
	sniffer  *capture.Sniffer
	pipeline *pipeline.Pipeline
}

// Handler HTTP 请求处理器
type Handler struct {
	renderer *Renderer
	broker   *sse.Broker
	pipe     *pipeline.Pipeline
	state    CaptureState
}

// NewHandler 创建处理器
func NewHandler(renderer *Renderer, broker *sse.Broker, pipe *pipeline.Pipeline) *Handler {
	return &Handler{
		renderer: renderer,
		broker:   broker,
		pipe:     pipe,
	}
}

// HandleIndex 渲染首页
func (h *Handler) HandleIndex() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// 初始统计数据
		data := map[string]any{
			"Stats": nil,
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := h.renderer.RenderPage(w, "layout.html", data); err != nil {
			slog.Error("渲染首页失败", "error", err)
			http.Error(w, "渲染失败", http.StatusInternalServerError)
		}
	}
}

// HandleDevices 返回网卡列表 HTML 片段
func (h *Handler) HandleDevices() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")

		// 带超时的网卡枚举（pcap 在某些环境下可能阻塞）
		type devResult struct {
			devices []capture.DeviceInfo
			err     error
		}
		ch := make(chan devResult, 1)
		go func() {
			devs, err := capture.ListDevices()
			ch <- devResult{devs, err}
		}()

		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()

		var devices []capture.DeviceInfo
		select {
		case res := <-ch:
			if res.err != nil {
				slog.Error("枚举网卡失败", "error", res.err)
				fmt.Fprint(w, `<select class="cyber-select" disabled><option>枚举网卡失败（需要管理员权限）</option></select>`)
				return
			}
			devices = res.devices
		case <-ctx.Done():
			slog.Warn("枚举网卡超时")
			fmt.Fprint(w, `<select class="cyber-select" disabled><option>枚举网卡超时（需要管理员权限）</option></select>`)
			return
		}

		data := map[string]any{"Devices": devices}
		if err := h.renderer.RenderPage(w, "partials/devices.html", data); err != nil {
			slog.Error("渲染网卡列表失败", "error", err)
		}
	}
}

// HandleStartCapture 启动抓包
func (h *Handler) HandleStartCapture() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h.state.mu.Lock()
		defer h.state.mu.Unlock()

		if h.state.running {
			http.Error(w, "抓包已在运行", http.StatusConflict)
			return
		}

		device := r.FormValue("device")
		if device == "" {
			http.Error(w, "未选择网卡", http.StatusBadRequest)
			return
		}

		bpfFilter := r.FormValue("filter")
		cfg := capture.DefaultConfig(device)
		if bpfFilter != "" {
			cfg.BPFFilter = bpfFilter
		}
		cfg.Timeout = time.Second // 非阻塞，1秒超时

		sniffer := capture.NewSniffer(cfg)
		ctx, cancel := context.WithCancel(context.Background())

		h.state.cancel = cancel
		h.state.running = true
		h.state.sniffer = sniffer

		rawCh := h.pipe.RawChan()

		// 启动抓包 Goroutine
		go func() {
			if err := sniffer.Run(ctx, rawCh); err != nil && ctx.Err() == nil {
				slog.Error("抓包异常退出", "error", err)
			}
		}()

		slog.Info("抓包已启动", "device", device, "filter", bpfFilter)
		w.WriteHeader(http.StatusNoContent)
	}
}

// HandleStopCapture 停止抓包
func (h *Handler) HandleStopCapture() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h.state.mu.Lock()
		defer h.state.mu.Unlock()

		if !h.state.running {
			http.Error(w, "未在抓包", http.StatusConflict)
			return
		}

		h.state.cancel()
		h.state.running = false
		h.state.sniffer = nil
		slog.Info("抓包已停止")
		w.WriteHeader(http.StatusNoContent)
	}
}

// PublishResult 将分析结果渲染为 HTML 片段并通过 SSE 推送。
func (h *Handler) PublishResult(result *pb.AnalysisResult) {
	// 拓扑节点数据
	nodeHTML, err := h.renderer.RenderPartial("partials/node.html", map[string]any{
		"Nodes": result.Nodes,
	})
	if err == nil && nodeHTML != "" {
		// SSE data 字段不允许换行，压缩为单行
		h.broker.Publish(sse.Event{
			Name: "topology-update",
			Data: compactHTML(nodeHTML),
		})
	}

	// 统计面板
	statsData := map[string]any{
		"TotalPackets": totalPackets(result),
		"ActiveNodes":  len(result.Nodes),
		"AnomalyCount": anomalyNodeCount(result),
		"UploadRate":   "—",
		"DownloadRate": "—",
	}
	statsHTML, err := h.renderer.RenderPartial("partials/stats.html", statsData)
	if err == nil {
		h.broker.Publish(sse.Event{
			Name: "stats",
			Data: compactHTML(statsHTML),
		})
	}

	// 告警（逐条推送）
	for _, a := range result.Anomalies {
		ts := time.Unix(0, a.TimestampNs).Format("15:04:05")
		alertData := map[string]any{
			"AlertType": a.Method,
			"Time":      ts,
			"SrcIP":     a.SrcIp,
			"DstIP":     a.DstIp,
			"Score":     fmt.Sprintf("%.4f", a.Score),
		}
		alertHTML, err := h.renderer.RenderPartial("partials/alert.html", alertData)
		if err == nil {
			h.broker.Publish(sse.Event{
				Name: "alert",
				Data: compactHTML(alertHTML),
			})
		}
	}
}

// compactHTML 将多行 HTML 压缩为单行（SSE data 字段要求）。
func compactHTML(s string) string {
	lines := strings.Split(s, "\n")
	var parts []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	return strings.Join(parts, " ")
}

func totalPackets(r *pb.AnalysisResult) int64 {
	var total int64
	for _, n := range r.Nodes {
		total += n.PacketCount
	}
	return total / 2 // 每包被 src 和 dst 各计一次
}

func anomalyNodeCount(r *pb.AnalysisResult) int {
	count := 0
	for _, n := range r.Nodes {
		if n.IsAnomalous {
			count++
		}
	}
	return count
}
