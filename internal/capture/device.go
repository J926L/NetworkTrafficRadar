// Package capture 封装 gopacket 网卡发现与抓包功能。
package capture

import (
	"fmt"
	"strings"

	"github.com/gopacket/gopacket/pcap"
)

// DeviceInfo 网卡信息
type DeviceInfo struct {
	Name        string   // 系统设备名（Windows 为 \Device\NPF_{GUID}）
	Description string   // 可读描述
	Addresses   []string // IP 地址列表
}

// ListDevices 枚举所有可用网卡，返回带 IP 地址的设备列表。
func ListDevices() ([]DeviceInfo, error) {
	devs, err := pcap.FindAllDevs()
	if err != nil {
		return nil, fmt.Errorf("枚举网卡失败: %w", err)
	}

	var result []DeviceInfo
	for _, d := range devs {
		info := DeviceInfo{
			Name:        d.Name,
			Description: d.Description,
		}
		for _, addr := range d.Addresses {
			info.Addresses = append(info.Addresses, addr.IP.String())
		}
		// 跳过无 IP 的设备
		if len(info.Addresses) > 0 {
			result = append(result, info)
		}
	}
	return result, nil
}

// DisplayName 返回人类可读的设备名。
// Windows 设备名为 GUID 格式，优先显示描述。
func (d DeviceInfo) DisplayName() string {
	if d.Description != "" {
		return fmt.Sprintf("%s (%s)", d.Description, strings.Join(d.Addresses, ", "))
	}
	return fmt.Sprintf("%s (%s)", d.Name, strings.Join(d.Addresses, ", "))
}
