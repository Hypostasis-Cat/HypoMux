package main

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
)

type commandMode int

const (
	launch commandMode = iota
	discover
	status
	links
	watch
	summary
	submit
	scheduling
	query
	versionInfo
	listCommands
	showSkill
	doctor
	probe
	preflight
	proxy
	support
	settings
	configure
	gateway
	steam
	rules
	permissions
	hotspot
	sharing
	natSummary
	natProbe
	firewall
	wfp
)

type commandSpec struct {
	path, method, arguments, description string
	mode                                 commandMode
}

var commands = []commandSpec{
	{"version", "", "[--agent]", "查看 CLI 和协议版本，可选查询后台与 Core", versionInfo},
	{"commands", "", "", "离线列出命令及其影响", listCommands},
	{"skill", "", "", "离线输出供 AI 助手使用的 HypoMux SKILL.md", showSkill},
	{"doctor", "hello", "", "检查安装和后台连接，不启动后台或联网探测", doctor},
	{"agent start", "", "", "启动后台，不自动接管网络", launch},
	{"status", "status", "", "查看聚合和速率", status},
	{"capabilities", "hello", "", "查看当前可用操作", discover},
	{"permissions", "hello", "", "查看各项 CLI 操作是否可申请本机确认", permissions},
	{"adapters list", "links", "", "查看链路", links},
	{"config show", "network.settings", "", "对照已保存配置和当前聚合池", settings},
	{"configure", "network.configure", "[--mode MODE] [--adapters ID ...] [--strategy NAME] [--weight ID=N ...] [--dry-run | --wait]", "一次提交多项网络变更", configure},
	{"mode set", "network.configure", "proxy|tun [--dry-run | --wait]", "停止聚合后切换模式", configure},
	{"adapters select", "network.configure", "ID ... [--dry-run | --wait]", "选择已授权的在线网卡", configure},
	{"adapters weight", "network.configure", "ID N [--dry-run | --wait]", "调整单卡权重，保留调度策略", configure},
	{"gateway status", "gateway.status", "", "查看匿名网关线路、时延、速率和备选节点使用情况", gateway},
	{"steam status", "steam.summary", "", "查看 Steam 下载优选配置与运行统计", steam},
	{"rules list", "rules.summary", "", "查看分流规则和订阅摘要", rules},
	{"hotspot status", "sharing.summary", "", "查看热点状态、共享验证和设备数", hotspot},
	{"hotspot start", "sharing.start", "[--dry-run | --wait]", "使用桌面已保存的热点配置共享当前 TUN 出口", sharing},
	{"hotspot stop", "sharing.stop", "[--dry-run | --wait]", "只停止当前 HypoMux 热点", sharing},
	{"nat status", "nat.summary", "", "查看最近一次 NAT 检测结果，不发送探测", natSummary},
	{"nat detect", "nat.probe", "--adapter ID", "聚合停止后经本机确认检测一张网卡的 IPv4 NAT 类型", natProbe},
	{"nat firewall", "nat.firewall.summary", "", "只读检查 Windows 防火墙对 NAT 检测的影响", firewall},
	{"wfp status", "wfp.summary", "", "检查本机 WFP 引擎可用性和严格路由设置", wfp},
	{"traffic watch", "status", "[--per-adapter] [--count N] [--duration DURATION]", "持续显示流量，Ctrl+C 结束", watch},
	{"traffic summary", "traffic", "[--count N] [--duration DURATION]", "只读汇总各链路有效采样、传输次数和峰值", summary},
	{"proxy show", "proxy.show", "", "查看生效中的本机代理端口与系统代理接管状态", proxy},
	{"diagnose", "diagnostics.probe", "[--adapter ID ...]", "经本机确认，对已选网卡发起联网体检", probe},
	{"diagnose --latest", "diagnostics.summary", "", "只读上次体检结果，不发起探测", probe},
	{"diagnostics latest", "diagnostics.summary", "", "等同于 diagnose --latest", probe},
	{"preflight", "tun.check", "", "按已保存设置预检 TUN 启动条件", preflight},
	{"report", "report", "", "汇总脱敏状态、链路和最近的体检及预检", support},
	{"start", "network.start", "[--wait]", "申请启动聚合", submit},
	{"stop", "network.stop", "[--session-id ID] [--wait]", "申请停止聚合", submit},
	{"scheduling set", "scheduling.set", "--strategy NAME [--weight ID=N ...] [--wait | --dry-run]", "修改新连接调度策略", scheduling},
	{"operation current", "operation.current", "[--wait] [--agent-id ID]", "找回本后台最近一次 CLI 操作", query},
	{"operation get", "operation.get", "(ID | --operation-id ID) [--wait] [--agent-id ID [--expected-strategy NAME]]", "查询操作结果", query},
}

func (c commandSpec) syntax() string {
	if c.arguments == "" {
		return c.path
	}
	syntax := c.path + " " + c.arguments
	switch c.mode {
	case submit, scheduling, configure, sharing:
		syntax += " [--agent-id ID [--operation-id ID]]"
	case probe, natProbe:
		if c.method != "diagnostics.summary" {
			syntax += " [--agent-id ID]"
		}
	}
	return syntax
}

type options struct {
	command                        commandSpec
	json, wait, dry, help          bool
	timeout, duration              time.Duration
	expectedStrategy               string
	withAgent                      bool
	strategy, operationID, agentID string
	sessionID                      string
	helpTopic                      string
	perAdapter, latest             bool
	count                          int
	adapterIDs                     []string
	edit                           control.NetworkEdit
}

func (o options) mutation() bool {
	return o.command.mode == submit || ((o.command.mode == scheduling || o.command.mode == configure || o.command.mode == sharing) && !o.dry)
}

func (o options) needsApproval() bool {
	return o.mutation() || o.command.method == "diagnostics.probe" || o.command.mode == natProbe
}

const defaultTimeout = 2 * time.Minute

const maxTimeout = 10 * time.Minute
const maxWatchDuration = 24 * time.Hour
const maxWatchCount = 1000000
const summaryCount = 6
const summaryDuration = 15 * time.Second

func parse(args []string) (options, error) {
	o := options{timeout: defaultTimeout}
	var words []string
	flags := make(map[string]bool)
	var invalid error
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			words = append(words, args[i+1:]...)
			break
		}
		flag, value, assigned := strings.Cut(arg, "=")
		switch flag {
		case "--json", "--wait", "--dry-run", "--help", "-h", "--version", "--agent", "--latest", "--per-adapter":
			if assigned {
				invalid = fmt.Errorf("%s 不接受参数", flag)
				continue
			}
		case "--timeout", "--strategy", "--agent-id", "--session-id", "--operation-id", "--duration", "--expected-strategy", "--count", "--adapter", "--mode", "--weight", "--adapters":
			if !assigned && i+1 < len(args) && !strings.HasPrefix(args[i+1], "--") && args[i+1] != "-h" {
				i++
				value = args[i]
			}
			if value == "" {
				invalid = fmt.Errorf("%s 缺少参数", flag)
				continue
			}
		default:
			if strings.HasPrefix(arg, "-") {
				invalid = fmt.Errorf("未知选项 %s", arg)
			} else {
				words = append(words, arg)
			}
			continue
		}
		if flags[flag] && flag != "--adapter" && flag != "--weight" {
			invalid = fmt.Errorf("重复选项 %s", flag)
		}
		flags[flag] = true
		switch flag {
		case "--mode":
			o.edit.Mode = value
		case "--adapters":
			o.edit.Adapters = append(o.edit.Adapters, value)
			for i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
				o.edit.Adapters = append(o.edit.Adapters, args[i])
			}
		case "--weight":
			id, raw, _ := strings.Cut(value, "=")
			if err := o.addWeight(id, raw); err != nil {
				invalid = err
			}
		case "--agent":
			o.withAgent = true
		case "--expected-strategy":
			o.expectedStrategy = value
		case "--per-adapter":
			o.perAdapter = true
		case "--latest":
			o.latest = true
		case "--operation-id":
			o.operationID = value
		case "--count":
			n, err := strconv.Atoi(value)
			if err != nil || n <= 0 || n > maxWatchCount {
				invalid = fmt.Errorf("--count 必须是 1 至 %d 的整数", maxWatchCount)
			} else {
				o.count = n
			}
		case "--duration":
			d, err := time.ParseDuration(value)
			if err != nil || d <= 0 || d > maxWatchDuration {
				invalid = fmt.Errorf("--duration 必须大于 0 且不超过 %s", maxWatchDuration)
			} else {
				o.duration = d
			}
		case "--adapter":
			if len(o.adapterIDs) >= 64 || len(value) > 96 || slices.Contains(o.adapterIDs, value) {
				invalid = errors.New("请指定至多 64 个不同的匿名网卡 ID")
			}
			o.adapterIDs = append(o.adapterIDs, value)
		case "--json":
			o.json = true
		case "--wait":
			o.wait = true
		case "--dry-run":
			o.dry = true
		case "--help", "-h":
			o.help = true
		case "--strategy":
			o.strategy = value
		case "--agent-id":
			o.agentID = value
		case "--session-id":
			o.sessionID = value
		case "--timeout":
			d, err := time.ParseDuration(value)
			if err != nil || d <= 0 || d > maxTimeout {
				invalid = errors.New("等待时间必须大于 0 且不超过 10 分钟")
			} else {
				o.timeout = d
			}
		}
	}
	if invalid != nil {
		return o, invalid
	}
	if flags["--version"] {
		if len(words) != 0 {
			return o, errors.New("--version 不能与其他命令一起使用")
		}
		words = append(words, "version")
	}
	if flags["--session-id"] && (len(words) != 1 || words[0] != "stop" || len(o.sessionID) > 96) {
		return o, errors.New("--session-id 仅用于 stop，长度不能超过 96 字节")
	}
	if len(words) == 0 || words[0] == "help" {
		if len(words) == 0 && !o.help && (o.wait || o.dry || o.withAgent || o.duration != 0 || o.expectedStrategy != "" || o.operationID != "" || flags["--strategy"] || flags["--agent-id"] || o.perAdapter || o.count > 0 || o.latest || len(o.adapterIDs) > 0 || flags["--adapters"] || flags["--weight"] || flags["--mode"]) {
			return o, errors.New("命令专属选项需要指定命令，请使用 hypomux-cli --help")
		}
		o.help = true
		if len(words) > 0 {
			words = words[1:]
		}
	}
	if o.latest && len(words) == 1 && words[0] == "diagnose" && !o.help {
		words = append(words, "--latest")
	}
	for _, spec := range commands {
		path := strings.Fields(spec.path)
		if o.help && len(words) <= len(path) && slices.Equal(words, path[:len(words)]) {
			o.helpTopic = strings.Join(words, " ")
			return o, nil
		}
		if len(words) < len(path) || !slices.Equal(words[:len(path)], path) {
			continue
		}
		tail := words[len(path):]
		if spec.mode == configure && !o.help {
			if err := o.parseEdit(spec.path, tail); err != nil {
				return o, err
			}
		} else if spec.path == "operation get" && !o.help {
			if len(tail) == 1 && !flags["--operation-id"] {
				o.operationID = tail[0]
			} else if len(tail) != 0 || !flags["--operation-id"] {
				return o, errors.New("请通过位置参数或 --operation-id 提供一个操作 ID")
			}
			if o.operationID == "" || len(o.operationID) > 96 {
				return o, errors.New("操作 ID 长度须为 1 至 96 字节")
			}
		} else if len(tail) != 0 && !(spec.path == "operation get" && o.help && len(tail) == 1) {
			continue
		}
		o.command = spec
		if o.help {
			o.helpTopic = spec.path
			return o, nil
		}
		if o.withAgent && spec.mode != versionInfo {
			return o, errors.New("--agent 仅用于 version")
		}
		if spec.mode == scheduling && !control.ValidSchedulingStrategy(o.strategy) {
			return o, fmt.Errorf("--strategy 必须是以下值之一：%s", strings.Join(control.SchedulingStrategies(), " | "))
		}
		if spec.mode != configure && (flags["--adapters"] || flags["--mode"] || (spec.mode != scheduling && flags["--weight"])) {
			return o, errors.New("该命令不支持网络配置选项")
		}
		if spec.mode == scheduling && len(o.edit.Weights) > 0 {
			o.command.mode, o.command.method, o.edit.Strategy = configure, "network.configure", o.strategy
		}
		if spec.mode != watch && o.perAdapter {
			return o, errors.New("--per-adapter 仅用于 traffic watch，traffic summary 已包含分卡数据")
		}
		if spec.mode != watch && spec.mode != summary && (o.count > 0 || o.duration != 0) {
			return o, errors.New("--count 和 --duration 仅用于 traffic watch 和 traffic summary")
		}
		if spec.mode == summary {
			o.perAdapter = true
			if o.count == 0 {
				o.count = summaryCount
			}
			if o.duration == 0 {
				o.duration = summaryDuration
			}
		}
		if spec.mode == natProbe && len(o.adapterIDs) != 1 {
			return o, errors.New("nat detect 需要一个 --adapter ID，ID 来自 adapters list")
		}
		if (o.latest && spec.path != "diagnose --latest") || (spec.mode != probe && spec.mode != natProbe && len(o.adapterIDs) > 0) {
			return o, errors.New("--latest 仅用于 diagnose，--adapter 仅用于 diagnose 和 nat detect")
		}
		if spec.method == "diagnostics.summary" && len(o.adapterIDs) > 0 {
			return o, errors.New("--latest 不能与 --adapter 同时使用")
		}
		if spec.mode != scheduling && spec.mode != configure && (flags["--strategy"] || o.dry && spec.mode != sharing) {
			return o, errors.New("该命令不支持 --strategy 或 --dry-run")
		}
		if flags["--agent-id"] && (!(o.needsApproval() || o.dry || spec.mode == query) || len(o.agentID) > 96) {
			return o, errors.New("--agent-id 仅用于操作查询、预览、变更、主动体检及 NAT 检测，长度不能超过 96 字节")
		}
		if flags["--operation-id"] && spec.path != "operation get" && (!o.mutation() || o.agentID == "" || !validCustomOperationID(o.operationID)) {
			return o, errors.New("--operation-id 仅用于操作查询和写入。写入时须指定 --agent-id，ID 须为 1 至 96 个 ASCII 字母、数字、连字符或下划线")
		}
		if o.expectedStrategy != "" && (spec.path != "operation get" || o.agentID == "" || !control.ValidSchedulingStrategy(o.expectedStrategy)) {
			return o, errors.New("--expected-strategy 仅用于 operation get，须配合 --agent-id 并指定有效的调度策略")
		}
		if o.wait && !o.mutation() && spec.mode != query {
			return o, errors.New("该命令不支持 --wait")
		}
		if spec.method == "sharing.start" && o.wait && !flags["--timeout"] {
			// Allow both the local confirmation and the 150 s Windows worker.
			o.timeout = 4 * time.Minute
		}
		return o, nil
	}
	return o, errors.New("无效命令，请使用 hypomux-cli --help")
}

func validCustomOperationID(id string) bool {
	return id != "" && len(id) <= 96 && strings.IndexFunc(id, func(r rune) bool {
		return !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_')
	}) < 0
}

func usage(topic string) string {
	var b strings.Builder
	b.WriteString("HypoMux CLI\n")
	for _, spec := range commands {
		if topic == "" || spec.path == topic || strings.HasPrefix(spec.path, topic+" ") {
			fmt.Fprintf(&b, "  hypomux-cli %-53s %s\n", spec.syntax(), spec.description)
		}
	}
	show := func(name string) bool { return topic == "" || topic == name || strings.HasPrefix(topic, name+" ") }
	b.WriteString("\n选项\n  --help          显示命令帮助\n  --json          标准输出仅写 JSON，持续模式每行一个对象\n  --timeout 2m    单次命令总时限。流量监视和汇总按每次请求和每次重连计时\n")
	if show("version") {
		b.WriteString("  --version       等同于 version，默认仅显示本地版本\n  --agent         同时查询后台和 Core 版本\n")
	}
	edit := show("configure") || show("mode") || topic == "adapters" || topic == "adapters select" || topic == "adapters weight"
	share := show("hotspot") && topic != "hotspot status"
	detect := show("nat") && topic != "nat status" && topic != "nat firewall"
	if show("start") || show("stop") || show("operation") || show("scheduling") || edit || share {
		b.WriteString("  --wait          等待操作完成，超时不取消已接受的操作。running 和退出码 0 仅表示已受理\n")
	}
	if show("operation") || show("start") || show("stop") || show("diagnose") || edit || show("scheduling") || share || detect {
		b.WriteString("  --agent-id ID   只对指定的后台实例查询或提交，ID 取自 JSON 的 agentID\n")
	}
	if show("start") || show("stop") || show("scheduling") || edit || share || topic == "" || topic == "operation" || topic == "operation get" {
		b.WriteString("  --operation-id ID  查询原操作或为写入指定唯一标识。写入时须同时指定 --agent-id，不能用于预览\n")
	}
	if topic == "" || topic == "operation" || topic == "operation get" {
		b.WriteString("  --expected-strategy NAME  配合 --agent-id 核对调度回执与原请求是否一致\n")
	}
	if show("traffic") {
		b.WriteString("  --count N       收到 N 条不同的状态后退出，最多 1000000 条\n  --duration DURATION  采集总时长，最长 24h，可与 --count 一起使用\n")
		if topic != "traffic summary" {
			b.WriteString("  --per-adapter   持续监视时附加同一采样的网卡速率和健康状态\n  示例  hypomux-cli traffic watch --per-adapter --count 10 --json\n")
		}
		if topic != "traffic watch" {
			fmt.Fprintf(&b, "汇总默认最多 %d 条状态或 %s，先到即停。valid_samples 为 0 表示缺少有效速率。\n  示例  hypomux-cli traffic summary --json\n", summaryCount, summaryDuration)
		}
	}
	if show("diagnose") {
		b.WriteString("  --adapter ID    使用 adapters list 返回的匿名 ID，可重复，默认全部已选在线网卡\n  --latest        仅查看最近一次体检，不能同时指定网卡\n")
	}
	if edit || show("scheduling") || share {
		b.WriteString("  --dry-run       只预览变更，无需确认，不写入配置\n")
	}
	if share {
		b.WriteString("热点只使用桌面已保存的配置。开启前须有运行中的 TUN 聚合。hotspot start --wait 默认等待 4 分钟。\n")
	}
	if show("stop") {
		b.WriteString("  --session-id ID 只停止该聚合会话。脚本应先核对启动回执中的 started_new_session 和 session_id。\n")
		b.WriteString("停止聚合也会停止正在共享的热点并断开接入设备，需同时允许热点操作。\n")
	}
	if detect {
		b.WriteString("  --adapter ID    从 adapters list 选一张已选、有 IPv4 的网卡。检测会向内置 STUN 服务器发送 UDP 数据包。\n")
	}
	if edit {
		b.WriteString("网卡 ID 来自 adapters list。只可选择已授权的在线网卡，权重范围为 1–100。切换模式前请先停止聚合。\n")
	}
	if show("configure") || topic == "adapters" || topic == "adapters select" {
		b.WriteString("指定网卡时会替换完整选卡列表，移出网卡会保留授权。\n")
	}
	if show("configure") || show("scheduling") {
		b.WriteString("  --weight ID=N   可重复指定，仅 weighted 策略按权重分配\n")
		fmt.Fprintf(&b, "策略  %s\n", strings.Join(control.SchedulingStrategies(), " | "))
	}
	if show("start") || show("stop") || show("scheduling") || show("diagnose") || edit || share || detect {
		b.WriteString("外部写操作和主动体检需在本机确认，最多等待确认 45 秒。\n")
	}
	if show("status") || show("adapters") || show("traffic") {
		b.WriteString("速率单位为字节/秒。sample_valid=false 表示暂无有效速率，不能当作空闲。\n")
	}
	if show("gateway") {
		b.WriteString("网关 JSON 速率单位为比特/秒，RTT 单位为毫秒。stale 表示采样已过期。\n")
	}
	b.WriteString("\n" +
		"退出码 0 成功，2 参数错误或协议版本不兼容，3 后台不可用，4 拒绝，5 冲突，\n" +
		"6 等待未完成或提交结果待确认，7 执行失败，8 需要清理。\n")
	return b.String()
}
