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
	submit
	scheduling
	query
	listCommands
	showVersion
)

type commandSpec struct {
	path, method, arguments, description string
	mode                                 commandMode
}

var commands = []commandSpec{
	{"version", "", "", "查看 CLI 版本", showVersion},
	{"commands", "", "", "离线列出命令及其影响", listCommands},
	{"agent start", "", "", "启动后台，不自动接管网络", launch},
	{"status", "status", "", "查看聚合和速率", status},
	{"capabilities", "hello", "", "查看当前可用操作", discover},
	{"adapters list", "links", "", "查看链路", links},
	{"traffic watch", "status", "[--count N] [--duration DURATION]", "持续显示流量", watch},
	{"start", "network.start", "[--wait] [--agent-id ID [--operation-id ID]]", "申请启动聚合", submit},
	{"stop", "network.stop", "[--wait] [--agent-id ID [--operation-id ID]]", "申请停止聚合", submit},
	{"scheduling set", "scheduling.set", "--strategy NAME [--dry-run | [--wait] [--agent-id ID [--operation-id ID]]]", "修改新连接调度策略", scheduling},
	{"operation get", "operation.get", "(ID | --operation-id ID) [--wait] [--agent-id ID [--expected-strategy NAME]]", "查询操作结果", query},
}

func (c commandSpec) syntax() string {
	if c.arguments == "" {
		return c.path
	}
	return c.path + " " + c.arguments
}

type options struct {
	command                        commandSpec
	json, wait, dry, help          bool
	timeout, duration              time.Duration
	count                          int
	strategy, operationID, agentID string
	expectedStrategy               string
	helpTopic                      string
}

func (o options) mutation() bool {
	return o.command.mode == submit || (o.command.mode == scheduling && !o.dry)
}

const defaultTimeout = 2 * time.Minute

const maxTimeout = 10 * time.Minute
const maxWatchDuration = 24 * time.Hour
const maxWatchCount = 1000000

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
		case "--json", "--wait", "--dry-run", "--help", "-h", "--version":
			if assigned {
				invalid = fmt.Errorf("%s 不接受参数", flag)
				continue
			}
		case "--timeout", "--strategy", "--agent-id", "--operation-id", "--count", "--duration", "--expected-strategy":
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
		if flags[flag] {
			invalid = fmt.Errorf("重复选项 %s", flag)
		}
		flags[flag] = true
		switch flag {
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
		case "--expected-strategy":
			o.expectedStrategy = value
		case "--agent-id":
			o.agentID = value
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
		case "--timeout":
			d, err := time.ParseDuration(value)
			if err != nil || d <= 0 || d > maxTimeout {
				invalid = fmt.Errorf("--timeout 必须大于 0 且不超过 %s", maxTimeout)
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
	if len(words) == 0 || words[0] == "help" {
		if len(words) == 0 && !o.help && (o.wait || o.dry || o.strategy != "" || o.expectedStrategy != "" || o.agentID != "" || o.operationID != "" || o.count != 0 || o.duration != 0) {
			return o, errors.New("命令专属选项需要指定命令，请使用 hypomux-cli --help")
		}
		o.help = true
		if len(words) > 0 {
			words = words[1:]
		}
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
		if spec.mode == query && !o.help {
			if len(tail) == 1 && !flags["--operation-id"] {
				o.operationID = tail[0]
			} else if len(tail) != 0 || !flags["--operation-id"] {
				return o, errors.New("请通过位置参数或 --operation-id 提供一个操作 ID")
			}
			if o.operationID == "" || len(o.operationID) > 96 {
				return o, errors.New("操作 ID 长度须为 1 至 96 字节")
			}
		} else if len(tail) != 0 && !(spec.mode == query && o.help && len(tail) == 1) {
			continue
		}
		o.command = spec
		if o.help {
			o.helpTopic = spec.path
			return o, nil
		}
		if spec.mode == scheduling && !control.ValidSchedulingStrategy(o.strategy) {
			return o, fmt.Errorf("--strategy 必须是以下值之一：%s", strings.Join(control.SchedulingStrategies(), " | "))
		}
		if spec.mode != scheduling && (flags["--strategy"] || o.dry) {
			return o, errors.New("--strategy 和 --dry-run 仅用于调度变更")
		}
		if flags["--agent-id"] && ((!o.mutation() && spec.mode != query) || len(o.agentID) > 96) {
			return o, errors.New("--agent-id 仅用于写入和操作查询，长度不能超过 96 字节")
		}
		if flags["--operation-id"] && spec.mode != query && (!o.mutation() || o.agentID == "" || !validCustomOperationID(o.operationID)) {
			return o, errors.New("--operation-id 仅用于操作查询和写入。写入时须指定 --agent-id，ID 须为 1 至 96 个 ASCII 字母、数字、连字符或下划线")
		}
		if o.expectedStrategy != "" && (spec.mode != query || o.agentID == "" || !control.ValidSchedulingStrategy(o.expectedStrategy)) {
			return o, errors.New("--expected-strategy 仅用于 operation get，须配合 --agent-id 并指定有效的调度策略")
		}
		if (o.count != 0 || o.duration != 0) && spec.mode != watch {
			return o, errors.New("--count 和 --duration 仅用于流量监视")
		}
		if o.wait && !o.mutation() && spec.mode != query {
			return o, errors.New("该命令不支持 --wait")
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
	b.WriteString("\n选项\n" +
		"  --help          显示命令帮助\n" +
		"  --version       等同于 version\n" +
		"  --json          标准输出仅写 JSON，持续模式每行一个对象\n" +
		"  --wait          等待操作完成，超时不取消后台已接受的操作\n" +
		"  --timeout 2m    单次命令总时限。流量监视按每次请求和每次重连计时\n" +
		"  --dry-run       预览调度变更，不请求写入\n" +
		"  --agent-id ID   写入或查询时指定后台实例\n" +
		"  --operation-id ID  使用预先保存的操作 ID，写入时须配合 --agent-id\n" +
		"  --expected-strategy NAME  在 operation get 中核对预先保存的调度策略，须配合 --agent-id\n" +
		"  --count N       输出 N 条流量快照后退出\n" +
		"  --duration DURATION  限制流量监视的总时长（含连接、重连和等待输出）\n\n")
	fmt.Fprintf(&b, "策略  %s\n", strings.Join(control.SchedulingStrategies(), " | "))
	b.WriteString("外部写操作需由本机用户确认。即时请求返回 running 和退出码 0 时，已有回执，可按 ID 查询。\n" +
		"退出码 0 成功，2 参数错误或协议版本不兼容，3 后台不可用，4 拒绝，5 冲突，\n" +
		"6 等待未完成或提交结果待确认，7 执行失败，8 需要清理。\n")
	return b.String()
}
