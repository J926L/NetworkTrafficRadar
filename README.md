# NetworkTrafficRadar

实时网络流量异常检测与可视化拓扑系统（Go + Python 微服务架构）。

## 运行方式

系统分双端运行，需两个终端。

### 1. Python 算法服务

使用 `pixi` 自动管理环境与依赖。终端 1：

```powershell
pixi run python-server
```

*(监听 gRPC `localhost:50051`)*

### 2. Go 主服务

**需管理员权限（用于底层抓包）。**终端 2：

```powershell
cd c:\dev\code\NetworkTrafficRadar

task build
.\bin\ntr.exe

# 或直接运行
go run ./cmd/ntr
```

*(监听 HTTP `http://localhost:8080`)*

## 项目说明

抓取网卡数据包，通过 AI 算法检测异常流量，并在前端呈现赛博朋克风格的力导向网络拓扑。

### 架构

- **Go 后端**: `gopacket`/`Npcap` 零拷贝抓包，Channel 流水线聚合，SSE 实时推送。
- **Python 算法**: 经 gRPC 通信，使用 `Z-Score` 与 `IsolationForest` 流式检测异常，`Apriori` 挖掘关联规则。
- **前端**: Vanilla JS + `htmx` + SSE，Canvas 手写力导向图引擎（含斥力阻尼与动态发光动画）。

### 环境要求

- **Windows**: Npcap
- **Go**: 1.26 (需 CGO)
- **Python**: 3.12 (由 `pixi` 管理)
