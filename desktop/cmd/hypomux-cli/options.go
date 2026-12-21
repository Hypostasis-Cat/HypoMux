package main

import (
	"errors"
	"fmt"
	"slices"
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
)

type commandSpec struct {
	path, method, arguments, description string
	mode                                 commandMode
}

var commands = []commandSpec{
	{"agent start", "", "", "启动后台，不自动接管网络", launch},
	{"status", "status", "", "查看聚合和速率", status},
	{"capabilities", "hello", "", "查看当前可用操作", discover},
	{"adapters list", "links", "", "查看链路", links},
	{"traffic watch", "status", "", "持续显示流量", watch},
	{"start", "network.start", "[--wait]", "申请启动聚合", submit},
	{"stop", "network.stop", "[--wait]", "申请停止聚合", submit},
	{"scheduling set", "scheduling.set", "--strategy NAME [--wait | --dry-run]", "修改新连接调度策略", scheduling},
	{"operation get", "operation.get", "ID [--wait] [--agent-id ID]", "查询操作结果", query},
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
	timeout                        time.Duration
	strategy, operationID, agentID string
	helpTopic                      string
}

func (o options) mutation() bool {
	return o.command.mode == submit || (o.command.mode == scheduling && !o.dry)
}

const defaultTimeout = 2 * time.Minute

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
		case "--json", "--wait", "--dry-run", "--help", "-h":
			if assigned {
				invalid = fmt.Errorf("%s 不接受参数", flag)
				continue
			}
		case "--timeout", "--strategy", "--agent-id":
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
		case "--agent-id":
			o.agentID = value
		case "--timeout":
			d, err := time.ParseDuration(value)
			if err != nil || d <= 0 || d > 10*time.Minute {
				invalid = errors.New("等待时间必须大于 0 且不超过 10 分钟")
			} else {
				o.timeout = d
			}
		}
	}
	if invalid != nil {
		return o, invalid
	}
	if len(words) == 0 || words[0] == "help" {
		if len(words) == 0 && !o.help && (o.wait || o.dry || flags["--strategy"] || flags["--agent-id"]) {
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
		if spec.mode == query && len(tail) == 1 && tail[0] != "" && len(tail[0]) <= 96 {
			o.operationID = tail[0]
		} else if len(tail) != 0 || (spec.mode == query && !o.help) {
			continue
		}
		o.command = spec
		if o.help {
			o.helpTopic = spec.path
			return o, nil
		}
		if spec.mode == scheduling && !control.ValidSchedulingStrategy(o.strategy) {
			return o, errors.New("请提供有效的 --strategy")
		}
		if spec.mode != scheduling && (flags["--strategy"] || o.dry) {
			return o, errors.New("--strategy 和 --dry-run 仅用于调度变更")
		}
		if flags["--agent-id"] && (spec.mode != query || len(o.agentID) > 96) {
			return o, errors.New("--agent-id 仅用于操作查询，长度不能超过 96 字节")
		}
		if o.wait && !o.mutation() && spec.mode != query {
			return o, errors.New("该命令不支持 --wait")
		}
		return o, nil
	}
	return o, errors.New("无效命令，请使用 hypomux-cli --help")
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
		"  --json          标准输出仅写 JSON，持续模式每行一个对象\n" +
		"  --wait          等待操作完成，超时不取消后台已接受的操作\n" +
		"  --timeout 2m    单次命令总时限。流量监视按每次请求和每次重连计时\n" +
		"  --dry-run       预览调度变更，不请求写入\n" +
		"  --agent-id ID   查询时核对 JSON 回执中的 agentID\n\n")
	fmt.Fprintf(&b, "策略  %s\n", strings.Join(control.SchedulingStrategies(), " | "))
	b.WriteString("外部写操作需由本机用户确认。即时请求返回 running 和退出码 0 时，已有回执，可按 ID 查询。\n" +
		"退出码 0 成功，2 参数错误或协议版本不兼容，3 后台不可用，4 拒绝，5 冲突，\n" +
		"6 等待未完成或提交结果待确认，7 执行失败，8 需要清理。\n")
	return b.String()
}
