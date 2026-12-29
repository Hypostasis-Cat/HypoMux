# HypoMux 桌面交互与验证

[桌面客户端](../../desktop/README.md)使用 Wails 和 React。当前界面的导航、控件和主题实现分别见[窗口框架](../../desktop/frontend/src/components/shell/AppShell.tsx)、[通用组件](../../desktop/frontend/src/components/ui/)和[主题目录](../../desktop/frontend/src/theme/)。

## 窗口与会话

[窗口](../../desktop/frontend/src/App.tsx)负责交互与草稿。[后台](backend-redesign.md)负责会话、启停和恢复。切换页面不会重新启动聚合。关闭窗口时按用户设置处理，重新打开时读取当前会话状态。外部客户端使用[本机控制接口](backend-control.md)。

首页显示聚合状态、上下行速率和参与工作的网卡。检查时区分待机、启动中、停止中、故障和遥测不可用。开发预览可以使用示例数据，实际会话读数失败时显示不可用。文档截图隐藏真实进程与网卡信息。

当后台报告 `cleanup_pending` 时，首页与托盘都提供重试恢复网络的入口。即使没有可用网卡也能重试。恢复前保持启动与独占维护不可用。系统代理被外部修改时保留新值并显示提示。恢复后核对状态、操作按钮和后续重连的视图一致。

## 页面功能

| 页面 | 检查内容 |
| --- | --- |
| 网络聚合 | 启停、模式、策略、网卡参与状态、权重、分流出口及会话统计 |
| 聚合策略 | 线路参与方式、日月用量、TCP 调度与 UDP 游戏选路、应用限速、站点出口，切换标签后保留草稿和保存操作 |
| 活动连接 | 筛选与排序、策略与实际出口、流量和时长、从连接创建分流规则、隐藏页面时暂停明细轮询 |
| 分流规则 | 进程、域名、IP 规则与订阅的匹配顺序，批量导入、冲突校验和保存反馈，代理服务器的端口与协议检测，手动规则、批量添加和活动连接中的出口与代理名称 |
| 工具与诊断 | Steam 地区记录与节点优选、聚合热点、链路体检、单卡与多卡对照、直链下载、NAT 和 MTU 检测 |
| 设置 | 语言、外观、网络与 DNS、配置文件、保存结果，外部工具总开关与五项 CLI 请求权限的加载、禁用和恢复 |

## 组件与交互

桌面前端优先使用 `@heroui/react`。相同操作先查[通用组件](../../desktop/frontend/src/components/ui/)，避免各页面分别定义一套间距、焦点和禁用样式。

[窗口框架](../../desktop/frontend/src/components/shell/AppShell.tsx)用一个 HeroUI `Surface` 包裹标题栏、侧栏和工作区。页面切换只更新内容，背景图放在窗口表面与内容之间。[玻璃样式](../../desktop/frontend/src/theme/glass.css)在现有 HeroUI 组件上按 [HeroUI 的 Glass 主题说明](https://heroui.pro/docs/react/getting-started/theming#glass)定义 `glass-light` 和 `glass-dark`。透明度只影响背景和卡片填充。高斯模糊通过 `backdrop-filter` 采样下方的壁纸。

新配置默认使用白色不透明背景。支持原生材质时，Wails 创建可透明合成的 WebView2。前端等 [Windows 主机](../../desktop/internal/platform/wails/appearance_windows.go)确认材质后再露出系统背景。Windows 11 22H2 起，云母优先使用 Mica Alt。亚克力在 0 px 时使用 Desktop Acrylic，Windows x64 上的 1–96 px 使用 [Windows Composition](../../desktop/internal/platform/wails/acrylic/layer_windows_amd64.go) 模糊窗口后方的内容，并由窗口底色补足对比度。自定义模糊不可用时回退到标准亚克力。

Windows 10 1803 至 Windows 11 21H2 使用透明 WebView2，避开 Wails 在旧系统上默认启用的普通模糊。仅当用户选择亚克力且系统允许透明效果时才请求 `ACCENT_ENABLE_ACRYLICBLURBEHIND`。该策略未公开保证兼容性，调用成功才返回 `fixedBlur`，切换材质时清除旧策略。浏览器和原生请求失败时保留应用内背景。检查外观迁移时，核对旧配置中的配色与本地图片，切换风格时确认草稿、滚动位置与焦点保持不变。

| 场景 | 现有组件和检查项 |
| --- | --- |
| 面板和弹窗 | `Panel` 使用 HeroUI 卡片，普通弹窗和确认框共用模糊遮罩。浅色、深色、透明材质下都要能分辨边界和选中项。 |
| 选择、开关和图标操作 | `Choice`、`Segments`、`Toggle`、`IconAction`。切换语言后保留选项 ID，只有图标时提供可读名称。 |
| 需要确认的操作 | `ConfirmAction` 默认聚焦取消。检查 Esc 返回原控件、等待时不能重复提交、失败后可在原处重试。 |
| 列表与编辑 | `useListShortcuts` 只响应当前列表。输入法选词、下拉菜单和弹窗优先处理按键。检查清空搜索、无结果和焦点返回。 |

在 `desktop/frontend` 运行 [`node qa/hero-usage.mjs`](../../desktop/frontend/qa/hero-usage.mjs) 可列出直接使用的 HeroUI 组件及原生控件位置。已检出官网时也会检查主题目录和 `website/docs` 下的组件，解析 Vue 模板需要安装官网依赖。清单按源码统计，共享封装只在定义处计数。[桌面控件测试](../../desktop/frontend/qa/hero-usage.test.mjs) 随 `pnpm test` 运行，发现新增的原生控件时会列出位置。发布说明保留 Markdown 表格，官网的 Vue 控件、文件下载和搜索结果链接使用 `@heroui/styles`。

## 验证方法

从 `desktop/frontend` 启动 `pnpm run dev`，打开 `/?fixture=design&engine=running&adapters=10`。在第 3 张网卡等待确认时切换第 4 张，检查其余开关的颜色和可操作性。全选后展开详情、滚到末行再刷新，检查已选数量和焦点位置。可把网卡数改成 0 或 32 覆盖空列表和长列表。浏览器预览中的模拟会话随整页重载重置。

桌面模式下选择本地图片、切换缩放和对齐，分别通过标题栏、Alt+F4 和托盘退出再重开。核对图片、布局、标题清晰度及移除后的撤销。原生关窗会先请求前端完成外观写入，最多等待 2.5 秒。若前端失去响应或进程被强制结束，最后一次编辑仍可能丢失。背景文件损坏时，应用提示使用默认背景，已有主题偏好应当保留。[最近一次验证](../validation/agent-desktop-2026-12-21.md)记录了检查条件和实机限制。

- 调整窗口大小，检查长网卡名、大量规则、空列表、中英文、深浅色、减少动效和键盘操作。
- 检查输入法确认、切换页面后返回、连续启停、启动中取消、数据中断、授权拒绝和重新打开窗口。操作失败时检查输入是否保留、能否重试。
- 在 Windows 上单独验证原生托盘、WebView2 和真实会话。
