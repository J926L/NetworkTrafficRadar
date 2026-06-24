package capture

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/gopacket/gopacket"
	"github.com/gopacket/gopacket/layers"
	"github.com/gopacket/gopacket/pcap"
)

// SnifferConfig 抓包配置
type SnifferConfig struct {
	Device    string        // 网卡设备名
	SnapLen   int32         // 捕获长度（字节），默认 1600
	Promisc   bool          // 混杂模式
	Timeout   time.Duration // 读取超时
	BPFFilter string        // BPF 过滤表达式，如 "tcp or udp"
}

// DefaultConfig 返回默认抓包配置。
func DefaultConfig(device string) SnifferConfig {
	return SnifferConfig{
		Device:    device,
		SnapLen:   1600,
		Promisc:   true,
		Timeout:   pcap.BlockForever,
		BPFFilter: "ip", // 仅捕获 IP 数据包
	}
}

// RawPacket 原始数据包（零拷贝后的安全拷贝）
type RawPacket struct {
	Data      []byte
	CaptureAt time.Time
}

// Sniffer 实时网络抓包器，基于 gopacket。
type Sniffer struct {
	cfg    SnifferConfig
	handle *pcap.Handle
}

// NewSniffer 创建抓包器。
func NewSniffer(cfg SnifferConfig) *Sniffer {
	return &Sniffer{cfg: cfg}
}

// Run 启动抓包主循环。
// 使用 ZeroCopyReadPacketData 零拷贝读取，立即拷贝到 RawPacket 后发送到 out。
// 阻塞直到 ctx 取消。
func (s *Sniffer) Run(ctx context.Context, out chan<- RawPacket) error {
	handle, err := pcap.OpenLive(s.cfg.Device, s.cfg.SnapLen, s.cfg.Promisc, s.cfg.Timeout)
	if err != nil {
		return fmt.Errorf("打开网卡 %s 失败: %w", s.cfg.Device, err)
	}
	defer handle.Close()
	s.handle = handle

	// 设置 BPF 过滤器（内核级过滤，减少用户态拷贝）
	if s.cfg.BPFFilter != "" {
		if err := handle.SetBPFFilter(s.cfg.BPFFilter); err != nil {
			return fmt.Errorf("设置 BPF 过滤器失败: %w", err)
		}
		slog.Info("BPF 过滤器已设置", "filter", s.cfg.BPFFilter)
	}

	slog.Info("抓包已启动", "device", s.cfg.Device)

	for {
		select {
		case <-ctx.Done():
			slog.Info("抓包已停止")
			return ctx.Err()
		default:
		}

		// 零拷贝读取 — 返回的 data 在下次调用后失效
		data, ci, err := handle.ZeroCopyReadPacketData()
		if err != nil {
			// 超时是正常的，继续
			if err == pcap.NextErrorTimeoutExpired {
				continue
			}
			slog.Warn("读取数据包失败", "error", err)
			continue
		}

		// 立即拷贝，释放底层 pcap 缓冲区
		copied := make([]byte, len(data))
		copy(copied, data)

		pkt := RawPacket{
			Data:      copied,
			CaptureAt: ci.Timestamp,
		}

		// 非阻塞发送，背压时丢弃
		select {
		case out <- pkt:
		default:
			slog.Warn("抓包 Channel 已满，丢弃数据包")
		}
	}
}

// Stats 返回抓包统计信息。
func (s *Sniffer) Stats() (*pcap.Stats, error) {
	if s.handle == nil {
		return nil, fmt.Errorf("抓包器未启动")
	}
	return s.handle.Stats()
}

// PacketFeature 解析后的数据包特征（五元组 + 元数据）
type PacketFeature struct {
	SrcIP      string
	DstIP      string
	SrcPort    uint16
	DstPort    uint16
	PacketSize int
	Timestamp  time.Time
	Protocol   string // "TCP" | "UDP" | "ICMP"
}

// Parser 高性能数据包解析器。
// 使用 DecodingLayerParser 复用解码结构，降低 GC 压力。
type Parser struct {
	// 复用的层结构
	eth  layers.Ethernet
	ip4  layers.IPv4
	ip6  layers.IPv6
	tcp  layers.TCP
	udp  layers.UDP
	icmp layers.ICMPv4

	parser  *gopacket.DecodingLayerParser
	decoded []gopacket.LayerType
}

// NewParser 创建解析器。
func NewParser() *Parser {
	p := &Parser{
		decoded: make([]gopacket.LayerType, 0, 6),
	}
	p.parser = gopacket.NewDecodingLayerParser(
		layers.LayerTypeEthernet,
		&p.eth, &p.ip4, &p.ip6, &p.tcp, &p.udp, &p.icmp,
	)
	// 忽略未注册的层类型，避免不必要的错误日志
	p.parser.IgnoreUnsupported = true
	return p
}

// Parse 解析原始数据包，提取五元组特征。
// 返回 ok=false 表示非 IP 数据包或解析失败。
func (p *Parser) Parse(raw RawPacket) (PacketFeature, bool) {
	if err := p.parser.DecodeLayers(raw.Data, &p.decoded); err != nil {
		// 部分解码失败是正常的（如未知上层协议）
	}

	var feat PacketFeature
	feat.PacketSize = len(raw.Data)
	feat.Timestamp = raw.CaptureAt

	hasIP := false
	for _, t := range p.decoded {
		switch t {
		case layers.LayerTypeIPv4:
			feat.SrcIP = p.ip4.SrcIP.String()
			feat.DstIP = p.ip4.DstIP.String()
			hasIP = true
		case layers.LayerTypeIPv6:
			feat.SrcIP = p.ip6.SrcIP.String()
			feat.DstIP = p.ip6.DstIP.String()
			hasIP = true
		case layers.LayerTypeTCP:
			feat.SrcPort = uint16(p.tcp.SrcPort)
			feat.DstPort = uint16(p.tcp.DstPort)
			feat.Protocol = "TCP"
		case layers.LayerTypeUDP:
			feat.SrcPort = uint16(p.udp.SrcPort)
			feat.DstPort = uint16(p.udp.DstPort)
			feat.Protocol = "UDP"
		case layers.LayerTypeICMPv4:
			feat.Protocol = "ICMP"
		}
	}

	if !hasIP {
		return feat, false
	}
	// 无传输层协议时标记为 OTHER
	if feat.Protocol == "" {
		feat.Protocol = "OTHER"
	}
	return feat, true
}
