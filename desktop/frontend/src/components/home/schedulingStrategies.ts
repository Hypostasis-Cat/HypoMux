// Stable UI strategy IDs; map the current engine boolean at the UI boundary.
// Add future strategies here only when the engine supports them.
export const schedulingStrategies = [
  {
    id: "maximum-speed",
    weighted: false,
    strategy: "round-robin",
    label: { zh: "最大速度优先", en: "Maximum speed first" },
    summary: { zh: "各条链路轮流接收新连接", en: "Rotate new connections across links" },
    description: {
      zh: "新连接轮流使用各张网卡。网速相差较大时，多连接下载建议试用“自适应速度”。",
      en: "New connections rotate across links. If their speeds differ widely, try Adaptive speed for downloads with multiple connections.",
    },
  },
  {
    id: "weighted",
    weighted: true,
    strategy: "weighted",
    label: { zh: "按照权重调度", en: "Schedule by weight" },
    summary: { zh: "按设定比例分配新连接", en: "Split new connections by weight" },
    description: {
      zh: "按下方权重比例分配新连接；权重越大，分配越多，不代表带宽占比或限速。",
      en: "Distribute new connections by the weights below. Higher weights receive more connections; these are not bandwidth shares or speed limits.",
    },
  },
  {
    id: "adaptive-throughput", strategy: "adaptive-throughput", weighted: false,
    label: { zh: "自适应速度", en: "Adaptive speed" },
    summary: { zh: "按持续下载速度和活跃下载数分配", en: "Balance by speed and active downloads" },
    description: {
      zh: "根据各网卡正在下载的连接数和持续速度分配新连接。总吞吐明显下降时恢复均分。并发很少时，单用快网卡可能更快。",
      en: "Place new connections based on active downloads and sustained speeds. A marked throughput drop restores equal shares. With few connections, the fastest link alone may work better.",
    },
  },
  {
    id: "elastic-throughput", strategy: "elastic-throughput", weighted: false,
    label: { zh: "弹性聚合（试用）", en: "Elastic aggregation (beta)" },
    summary: { zh: "按各链路的实际吞吐量调度新 TCP 连接", en: "Route new TCP flows by throughput" },
    description: {
      zh: "按各网卡的实际交付速度和活跃下载数分配新 TCP 连接，已有连接保持原出口。UDP 默认使用自适应策略，可在「聚合策略」单独开启游戏优化。",
      en: "Place new TCP connections by throughput and active downloads. Existing connections stay bound. UDP uses adaptive scheduling by default. Enable Game mode separately in Policies.",
    },
  },
  {
    id: "latency-first", strategy: "latency-first", weighted: false,
    label: { zh: "低延迟优先", en: "Low latency first" },
    summary: { zh: "优先选择延迟、抖动和丢包较低的链路", en: "Favor low latency, jitter and loss" },
    description: {
      zh: "按目标探测择优，数据不足时使用公共探测估计。游戏请使用虚拟网卡模式；UDP 故障时尝试切换，已有 TCP 不迁移，不保证游戏不断线。",
      en: "Prefer lower latency, jitter and probe loss; public probes are fallback estimates. Use TUN mode for games. Attempts UDP failover; established TCP stays bound. Game sessions may reconnect.",
    },
  },
] as const;

export const getSchedulingStrategy = (weighted: boolean, selected?: string) =>
  schedulingStrategies.find((item) => item.strategy === selected) ?? schedulingStrategies.find((item) => item.weighted === weighted)!;
