/**
 * @file topology.js
 * @description Canvas 拓扑渲染引擎 — 力导向布局 + 异常动画
 *
 * 监听 #node-data 的 DOM 变更（由 htmx SSE 驱动），
 * 解析 data-* 属性并用 Fruchterman-Reingold 力导向算法布局节点。
 */

// ═══════════════════════════════════════════════════════
// 类型定义 (JSDoc)
// ═══════════════════════════════════════════════════════

/**
 * @typedef {Object} TopoNode
 * @property {string}   ip            - 节点 IP 地址
 * @property {boolean}  isAnomalous   - 是否异常
 * @property {number}   trafficWeight - 流量权重 (0-1)
 * @property {number}   packetCount   - 包计数
 * @property {string[]} connections   - 连接的 IP 列表
 * @property {number}   x             - Canvas X 坐标
 * @property {number}   y             - Canvas Y 坐标
 * @property {number}   vx            - X 方向速度
 * @property {number}   vy            - Y 方向速度
 */

/**
 * @typedef {Object} TopoEdge
 * @property {string} source  - 源 IP
 * @property {string} target  - 目标 IP
 * @property {number} weight  - 边权重
 */

/**
 * @typedef {Object} Particle
 * @property {number} progress - 沿边的进度 [0, 1]
 * @property {number} speed    - 移动速度
 */

// ═══════════════════════════════════════════════════════
// TopologyRenderer
// ═══════════════════════════════════════════════════════

class TopologyRenderer {
    // ── 颜色常量 ──
    static COLOR_CYAN    = '#00ffd5';
    static COLOR_MAGENTA = '#ff2d55';
    static COLOR_PURPLE  = '#a855f7';
    static COLOR_BG      = '#0a0e17';
    static COLOR_EDGE    = '#1e4a6e';
    static COLOR_LABEL   = '#e2e8f0';
    static COLOR_MUTED   = '#64748b';

    // ── 布局参数 ──
    static REPULSION       = 8000;
    static SPRING_K        = 0.005;
    static SPRING_LENGTH   = 150;
    static DAMPING         = 0.85;
    static MIN_VELOCITY    = 0.01;
    static ITERATIONS      = 3;

    // ── 渲染参数 ──
    static NODE_MIN_R      = 6;
    static NODE_MAX_R       = 24;
    static LABEL_FONT      = '11px "JetBrains Mono", monospace';
    static TOOLTIP_FONT    = '12px "JetBrains Mono", monospace';
    static PARTICLE_COUNT  = 3;
    static PARTICLE_SPEED  = 0.008;

    /**
     * @param {string} canvasId    - Canvas 元素 ID
     * @param {string} dataId     - 隐藏 data 容器 ID
     * @param {string} tooltipId  - Tooltip 元素 ID
     */
    constructor(canvasId = 'topology-canvas', dataId = 'node-data', tooltipId = 'topology-tooltip') {
        /** @type {HTMLCanvasElement} */
        this.canvas = document.getElementById(canvasId);
        /** @type {CanvasRenderingContext2D} */
        this.ctx = this.canvas.getContext('2d');
        /** @type {HTMLElement} */
        this.dataContainer = document.getElementById(dataId);
        /** @type {HTMLElement} */
        this.tooltip = document.getElementById(tooltipId);

        /** @type {Map<string, TopoNode>} */
        this.nodes = new Map();
        /** @type {TopoEdge[]} */
        this.edges = [];
        /** @type {Map<string, Particle[]>} */
        this.particles = new Map();

        /** @type {number} */
        this.animationTime = 0;
        /** @type {number|null} */
        this.rafId = null;
        /** @type {string|null} */
        this.hoveredNodeIp = null;
        /** @type {{x: number, y: number}} */
        this.mouse = { x: 0, y: 0 };

        this._init();
    }

    // ── 初始化 ──

    _init() {
        this._resize();
        this._setupResizeObserver();
        this._setupMutationObserver();
        this._setupMouseEvents();
        this._startRenderLoop();
    }

    /** 设置 Canvas 尺寸为容器尺寸（devicePixelRatio 适配） */
    _resize() {
        const parent = this.canvas.parentElement;
        const dpr = window.devicePixelRatio || 1;
        const w = parent.clientWidth;
        const h = parent.clientHeight;

        this.canvas.width  = w * dpr;
        this.canvas.height = h * dpr;
        this.canvas.style.width  = w + 'px';
        this.canvas.style.height = h + 'px';

        this.ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
        this.width  = w;
        this.height = h;
    }

    _setupResizeObserver() {
        const ro = new ResizeObserver(() => this._resize());
        ro.observe(this.canvas.parentElement);
    }

    // ── DOM 数据监听 ──

    _setupMutationObserver() {
        if (!this.dataContainer) return;

        const observer = new MutationObserver(() => {
            this._parseNodeData();
        });

        observer.observe(this.dataContainer, {
            childList: true,
            subtree: true,
            characterData: true,
        });

        // 初始解析
        this._parseNodeData();
    }

    /** 从 #node-data 的 DOM 元素读取拓扑数据 */
    _parseNodeData() {
        const spans = this.dataContainer.querySelectorAll('.node-info');
        if (spans.length === 0) return;

        // 隐藏空状态提示
        const emptyState = document.getElementById('topology-empty-state');
        if (emptyState) emptyState.style.display = 'none';

        /** @type {Set<string>} */
        const currentIps = new Set();
        /** @type {Set<string>} 边去重键 */
        const edgeKeys = new Set();

        this.edges = [];

        spans.forEach((span) => {
            const ip          = span.dataset.ip || '';
            const isAnomalous = span.dataset.anomalous === 'true';
            const weight      = parseFloat(span.dataset.weight) || 0;
            const count       = parseInt(span.dataset.count, 10) || 0;
            const connStr     = span.dataset.connections || '';
            const connections  = connStr ? connStr.split(',').map(s => s.trim()).filter(Boolean) : [];

            currentIps.add(ip);

            // 更新或创建节点
            if (this.nodes.has(ip)) {
                const node = this.nodes.get(ip);
                node.isAnomalous   = isAnomalous;
                node.trafficWeight = weight;
                node.packetCount   = count;
                node.connections   = connections;
            } else {
                this.nodes.set(ip, {
                    ip,
                    isAnomalous,
                    trafficWeight: weight,
                    packetCount:   count,
                    connections,
                    x:  this.width  * 0.2 + Math.random() * this.width  * 0.6,
                    y:  this.height * 0.2 + Math.random() * this.height * 0.6,
                    vx: 0,
                    vy: 0,
                });
            }

            // 构建边
            connections.forEach((targetIp) => {
                const key = [ip, targetIp].sort().join('-');
                if (!edgeKeys.has(key)) {
                    edgeKeys.add(key);
                    this.edges.push({
                        source: ip,
                        target: targetIp,
                        weight: weight,
                    });

                    // 初始化粒子
                    if (!this.particles.has(key)) {
                        /** @type {Particle[]} */
                        const pts = [];
                        for (let i = 0; i < TopologyRenderer.PARTICLE_COUNT; i++) {
                            pts.push({
                                progress: Math.random(),
                                speed: TopologyRenderer.PARTICLE_SPEED * (0.5 + Math.random()),
                            });
                        }
                        this.particles.set(key, pts);
                    }
                }
            });
        });

        // 移除已消失的节点
        for (const ip of this.nodes.keys()) {
            if (!currentIps.has(ip)) {
                this.nodes.delete(ip);
            }
        }

        // 清理无效的粒子
        for (const key of this.particles.keys()) {
            if (!edgeKeys.has(key)) {
                this.particles.delete(key);
            }
        }
    }

    // ── 力导向布局 ──

    /** 执行一帧的力导向迭代 */
    _applyForces() {
        const nodeArr = Array.from(this.nodes.values());
        const n = nodeArr.length;
        if (n === 0) return;

        for (let iter = 0; iter < TopologyRenderer.ITERATIONS; iter++) {
            // 斥力 (节点间)
            for (let i = 0; i < n; i++) {
                for (let j = i + 1; j < n; j++) {
                    const a = nodeArr[i];
                    const b = nodeArr[j];
                    let dx = a.x - b.x;
                    let dy = a.y - b.y;
                    let dist = Math.sqrt(dx * dx + dy * dy) || 1;

                    const force = TopologyRenderer.REPULSION / (dist * dist);
                    const fx = (dx / dist) * force;
                    const fy = (dy / dist) * force;

                    a.vx += fx;
                    a.vy += fy;
                    b.vx -= fx;
                    b.vy -= fy;
                }
            }

            // 弹力 (边)
            this.edges.forEach((edge) => {
                const a = this.nodes.get(edge.source);
                const b = this.nodes.get(edge.target);
                if (!a || !b) return;

                let dx = b.x - a.x;
                let dy = b.y - a.y;
                let dist = Math.sqrt(dx * dx + dy * dy) || 1;

                const displacement = dist - TopologyRenderer.SPRING_LENGTH;
                const force = TopologyRenderer.SPRING_K * displacement;
                const fx = (dx / dist) * force;
                const fy = (dy / dist) * force;

                a.vx += fx;
                a.vy += fy;
                b.vx -= fx;
                b.vy -= fy;
            });

            // 应用速度 + 阻尼 + 边界约束
            const padding = 40;
            nodeArr.forEach((node) => {
                node.vx *= TopologyRenderer.DAMPING;
                node.vy *= TopologyRenderer.DAMPING;

                if (Math.abs(node.vx) < TopologyRenderer.MIN_VELOCITY) node.vx = 0;
                if (Math.abs(node.vy) < TopologyRenderer.MIN_VELOCITY) node.vy = 0;

                node.x += node.vx;
                node.y += node.vy;

                // 边界限制
                node.x = Math.max(padding, Math.min(this.width  - padding, node.x));
                node.y = Math.max(padding, Math.min(this.height - padding, node.y));
            });
        }
    }

    // ── 鼠标交互 ──

    _setupMouseEvents() {
        this.canvas.addEventListener('mousemove', (e) => {
            const rect = this.canvas.getBoundingClientRect();
            this.mouse.x = e.clientX - rect.left;
            this.mouse.y = e.clientY - rect.top;

            this.hoveredNodeIp = null;

            for (const node of this.nodes.values()) {
                const r = this._nodeRadius(node);
                const dx = this.mouse.x - node.x;
                const dy = this.mouse.y - node.y;
                if (dx * dx + dy * dy <= (r + 5) * (r + 5)) {
                    this.hoveredNodeIp = node.ip;
                    break;
                }
            }

            this._updateTooltip();
        });

        this.canvas.addEventListener('mouseleave', () => {
            this.hoveredNodeIp = null;
            this._updateTooltip();
        });
    }

    _updateTooltip() {
        if (!this.tooltip) return;

        if (!this.hoveredNodeIp || !this.nodes.has(this.hoveredNodeIp)) {
            this.tooltip.classList.add('hidden');
            this.canvas.style.cursor = 'default';
            return;
        }

        const node = this.nodes.get(this.hoveredNodeIp);
        this.tooltip.classList.remove('hidden');
        this.canvas.style.cursor = 'pointer';

        this.tooltip.innerHTML = `
            <div class="space-y-1">
                <div class="font-semibold" style="color: ${node.isAnomalous ? TopologyRenderer.COLOR_MAGENTA : TopologyRenderer.COLOR_CYAN};">
                    ${node.ip}
                </div>
                <div style="color: var(--text-muted);">
                    包数: <span class="font-mono" style="color: var(--text-primary);">${node.packetCount.toLocaleString()}</span>
                </div>
                <div style="color: var(--text-muted);">
                    权重: <span class="font-mono" style="color: var(--text-primary);">${node.trafficWeight.toFixed(3)}</span>
                </div>
                <div style="color: var(--text-muted);">
                    连接: <span class="font-mono" style="color: var(--text-primary);">${node.connections.length}</span>
                </div>
                ${node.isAnomalous ? '<div style="color: ' + TopologyRenderer.COLOR_MAGENTA + ';">⚠ 异常节点</div>' : ''}
            </div>
        `;

        // 定位
        const offset = 15;
        let left = this.mouse.x + offset;
        let top  = this.mouse.y + offset;

        const ttRect = this.tooltip.getBoundingClientRect();
        const parentRect = this.canvas.parentElement.getBoundingClientRect();

        if (left + ttRect.width > parentRect.width) {
            left = this.mouse.x - ttRect.width - offset;
        }
        if (top + ttRect.height > parentRect.height) {
            top = this.mouse.y - ttRect.height - offset;
        }

        this.tooltip.style.left = left + 'px';
        this.tooltip.style.top  = top + 'px';
    }

    // ── 渲染 ──

    /**
     * 计算节点半径
     * @param {TopoNode} node
     * @returns {number}
     */
    _nodeRadius(node) {
        const base = TopologyRenderer.NODE_MIN_R +
            node.trafficWeight * (TopologyRenderer.NODE_MAX_R - TopologyRenderer.NODE_MIN_R);

        if (node.isAnomalous) {
            return base + Math.sin(this.animationTime * 4) * 3;
        }
        return base;
    }

    /** 绘制网格背景 */
    _drawBackground() {
        const ctx = this.ctx;
        ctx.fillStyle = TopologyRenderer.COLOR_BG;
        ctx.fillRect(0, 0, this.width, this.height);

        // 点阵网格
        ctx.fillStyle = '#ffffff08';
        const spacing = 40;
        for (let x = spacing; x < this.width; x += spacing) {
            for (let y = spacing; y < this.height; y += spacing) {
                ctx.beginPath();
                ctx.arc(x, y, 0.5, 0, Math.PI * 2);
                ctx.fill();
            }
        }
    }

    /** 绘制所有边 */
    _drawEdges() {
        const ctx = this.ctx;

        this.edges.forEach((edge) => {
            const a = this.nodes.get(edge.source);
            const b = this.nodes.get(edge.target);
            if (!a || !b) return;

            const lineWidth = 0.5 + edge.weight * 2.5;
            const alpha = 0.15 + edge.weight * 0.35;

            // 主线
            ctx.beginPath();
            ctx.moveTo(a.x, a.y);
            ctx.lineTo(b.x, b.y);
            ctx.strokeStyle = this._rgba(TopologyRenderer.COLOR_EDGE, alpha);
            ctx.lineWidth = lineWidth;
            ctx.stroke();

            // 流动粒子
            const key = [edge.source, edge.target].sort().join('-');
            const pts = this.particles.get(key);
            if (pts) {
                pts.forEach((p) => {
                    p.progress += p.speed;
                    if (p.progress > 1) p.progress -= 1;

                    const px = a.x + (b.x - a.x) * p.progress;
                    const py = a.y + (b.y - a.y) * p.progress;

                    ctx.beginPath();
                    ctx.arc(px, py, 1.5, 0, Math.PI * 2);
                    ctx.fillStyle = this._rgba(TopologyRenderer.COLOR_CYAN, 0.6);
                    ctx.fill();
                });
            }
        });
    }

    /** 绘制所有节点 */
    _drawNodes() {
        const ctx = this.ctx;

        this.nodes.forEach((node) => {
            const r = this._nodeRadius(node);
            const isHovered = node.ip === this.hoveredNodeIp;

            if (node.isAnomalous) {
                this._drawAnomalousNode(node, r, isHovered);
            } else {
                this._drawNormalNode(node, r, isHovered);
            }

            // IP 标签
            ctx.font = TopologyRenderer.LABEL_FONT;
            ctx.textAlign = 'center';
            ctx.textBaseline = 'top';
            ctx.fillStyle = this._rgba(
                TopologyRenderer.COLOR_LABEL,
                isHovered ? 1.0 : 0.7
            );
            ctx.fillText(node.ip, node.x, node.y + r + 6);
        });
    }

    /**
     * 绘制正常节点
     * @param {TopoNode} node
     * @param {number} r
     * @param {boolean} isHovered
     */
    _drawNormalNode(node, r, isHovered) {
        const ctx = this.ctx;

        // 外发光
        if (isHovered) {
            const gradient = ctx.createRadialGradient(node.x, node.y, r, node.x, node.y, r * 2.5);
            gradient.addColorStop(0, this._rgba(TopologyRenderer.COLOR_CYAN, 0.3));
            gradient.addColorStop(1, this._rgba(TopologyRenderer.COLOR_CYAN, 0));
            ctx.beginPath();
            ctx.arc(node.x, node.y, r * 2.5, 0, Math.PI * 2);
            ctx.fillStyle = gradient;
            ctx.fill();
        }

        // 主圆
        ctx.beginPath();
        ctx.arc(node.x, node.y, r, 0, Math.PI * 2);
        ctx.fillStyle = this._rgba(TopologyRenderer.COLOR_CYAN, isHovered ? 0.9 : 0.7);
        ctx.fill();

        // 内核亮点
        ctx.beginPath();
        ctx.arc(node.x - r * 0.25, node.y - r * 0.25, r * 0.3, 0, Math.PI * 2);
        ctx.fillStyle = this._rgba('#ffffff', 0.3);
        ctx.fill();
    }

    /**
     * 绘制异常节点（脉冲光晕 + 闪烁）
     * @param {TopoNode} node
     * @param {number} r
     * @param {boolean} isHovered
     */
    _drawAnomalousNode(node, r, isHovered) {
        const ctx = this.ctx;
        const t = this.animationTime;

        // 闪烁 alpha
        const blinkAlpha = 0.5 + Math.sin(t * 6) * 0.25 + 0.25;

        // 多层脉冲光晕
        for (let i = 3; i >= 1; i--) {
            const pulseR = r + i * 8 + Math.sin(t * 3 + i) * 4;
            const alpha = (0.12 / i) * blinkAlpha;
            ctx.beginPath();
            ctx.arc(node.x, node.y, pulseR, 0, Math.PI * 2);
            ctx.fillStyle = this._rgba(TopologyRenderer.COLOR_MAGENTA, alpha);
            ctx.fill();
        }

        // 主圆
        ctx.beginPath();
        ctx.arc(node.x, node.y, r, 0, Math.PI * 2);
        ctx.fillStyle = this._rgba(TopologyRenderer.COLOR_MAGENTA, blinkAlpha * (isHovered ? 1.0 : 0.85));
        ctx.fill();

        // 环
        ctx.beginPath();
        ctx.arc(node.x, node.y, r + 3, 0, Math.PI * 2);
        ctx.strokeStyle = this._rgba(TopologyRenderer.COLOR_MAGENTA, blinkAlpha * 0.5);
        ctx.lineWidth = 1;
        ctx.stroke();
    }

    /**
     * 将 hex 颜色转为 rgba
     * @param {string} hex
     * @param {number} alpha
     * @returns {string}
     */
    _rgba(hex, alpha) {
        const r = parseInt(hex.slice(1, 3), 16);
        const g = parseInt(hex.slice(3, 5), 16);
        const b = parseInt(hex.slice(5, 7), 16);
        return `rgba(${r},${g},${b},${alpha})`;
    }

    // ── 渲染循环 ──

    _startRenderLoop() {
        const loop = (timestamp) => {
            this.animationTime = timestamp / 1000;
            this._applyForces();
            this._render();
            this.rafId = requestAnimationFrame(loop);
        };
        this.rafId = requestAnimationFrame(loop);
    }

    _render() {
        this._drawBackground();
        this._drawEdges();
        this._drawNodes();
    }

    /** 销毁渲染器 */
    destroy() {
        if (this.rafId !== null) {
            cancelAnimationFrame(this.rafId);
            this.rafId = null;
        }
    }
}

// ═══════════════════════════════════════════════════════
// 初始化
// ═══════════════════════════════════════════════════════

/** @type {TopologyRenderer|null} */
let topologyInstance = null;

document.addEventListener('DOMContentLoaded', () => {
    const canvas = document.getElementById('topology-canvas');
    if (canvas) {
        topologyInstance = new TopologyRenderer();
    }
});
