// hypomux-cli is a short-lived local Agent client. It never starts a Core,
// reads user settings from disk, or obtains network privileges.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/agentclient"
	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/control"
)

const usage = `HypoMux CLI
  hypomux-cli agent start                       启动后台，不自动接管网络
  hypomux-cli status                            查看聚合和速率
  hypomux-cli capabilities                      查看当前可用操作
  hypomux-cli adapters list                     查看链路
  hypomux-cli traffic watch                     持续显示流量
  hypomux-cli start | stop [--wait]             申请启停聚合
  hypomux-cli scheduling set --strategy NAME    修改新连接调度策略
  hypomux-cli operation get ID [--wait]         查询操作结果

选项
  --json        标准输出仅写 JSON，持续模式每行一个对象
  --wait        等待操作完成，超时不取消已接受的操作
  --timeout 30s 等待上限，支持 ms、s、m
  --dry-run     仅预览调度变更，不发出写请求

策略  round-robin | weighted | latency-first | adaptive-throughput
外部写操作需由本机用户确认。退出码 0 成功，2 参数错误，3 后台不可用，
4 拒绝，5 冲突，6 仍在等待，7 执行失败，8 需要清理。
`

type options struct {
	json, wait, dry bool
	timeout         time.Duration
	method          string
	args            []any
	watch, task     bool
}

func parse(args []string) (options, error) {
	o := options{timeout: 2 * time.Minute}
	var words []string
	strategy := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
			o.json = true
		case "--wait":
			o.wait = true
		case "--dry-run":
			o.dry = true
		case "--timeout", "--strategy":
			flag := args[i]
			i++
			if i == len(args) {
				return o, fmt.Errorf("%s 缺少参数", flag)
			}
			if flag == "--timeout" {
				d, err := time.ParseDuration(args[i])
				if err != nil || d <= 0 || d > 10*time.Minute {
					return o, errors.New("等待时间必须大于 0 且不超过 10 分钟")
				}
				o.timeout = d
			} else {
				strategy = args[i]
			}
		default:
			words = append(words, args[i])
		}
	}
	if len(words) == 3 && words[0] == "operation" && words[1] == "get" && len(words[2]) <= 96 && words[2] != "" {
		o.method = "operation.get"
		o.args = []any{words[2], o.wait}
	} else {
		switch strings.Join(words, " ") {
		case "", "help", "--help", "-h":
			o.method = "help"
		case "capabilities":
			o.method = "hello"
		case "agent start":
			o.method = "agent.start"
		case "status":
			o.method = "status"
		case "adapters list":
			o.method = "links"
		case "traffic watch":
			o.method = "status"
			o.watch = true
		case "start", "stop":
			o.method = "network." + words[0]
			o.task = true
		case "scheduling set":
			if !slices.Contains([]string{"round-robin", "weighted", "latency-first", "adaptive-throughput"}, strategy) {
				return o, errors.New("请提供有效的 --strategy")
			}
			o.method = "scheduling.set"
			o.task = !o.dry
			o.args = []any{strategy, o.dry}
		default:
			return o, errors.New("无效命令，请使用 hypomux-cli --help")
		}
	}
	if (o.dry || strategy != "") && o.method != "scheduling.set" {
		return o, errors.New("--strategy 和 --dry-run 仅用于调度变更")
	}
	if o.wait && !o.task && o.method != "operation.get" {
		return o, errors.New("该命令不支持 --wait")
	}
	return o, nil
}

type output struct {
	Schema      int            `json:"schemaVersion"`
	Status      string         `json:"status"`
	OperationID string         `json:"operationID,omitempty"`
	Data        any            `json:"data,omitempty"`
	Error       *control.Error `json:"error,omitempty"`
}

func failed(err error, code string) output {
	var detail *control.Error
	if !errors.As(err, &detail) {
		detail = control.Failure(code, err.Error())
	}
	return output{Status: "failed", Error: detail}
}
func exitCode(e *control.Error) int {
	if e == nil {
		return 0
	}
	switch e.Code {
	case "invalid", "version":
		return 2
	case "offline":
		return 3
	case "forbidden", "denied", "approval_required":
		return 4
	case "conflict", "busy", "stale", "closing", "unknown":
		return 5
	case "pending":
		return 6
	case "cleanup":
		return 8
	default:
		return 7
	}
}
func command(ctx context.Context, client agentclient.Client, o options) output {
	ctx, cancel := context.WithTimeout(ctx, o.timeout)
	defer cancel()
	app, hello, err := agentclient.Connect(ctx, client)
	if o.method == "agent.start" && err != nil {
		if err = agentclient.LaunchSibling("hypomux.exe", "--background"); err != nil {
			return failed(err, "offline")
		}
		for attempts := 0; attempts < 50; attempts++ {
			select {
			case <-ctx.Done():
				return failed(ctx.Err(), "offline")
			case <-time.After(100 * time.Millisecond):
			}
			app, hello, err = agentclient.Connect(ctx, client)
			if err == nil {
				break
			}
		}
	}
	if err != nil {
		return failed(err, "offline")
	}
	if o.method == "agent.start" || o.method == "hello" {
		return output{Status: "ok", Data: hello}
	}
	if !slices.Contains(hello.Methods, o.method) {
		return failed(errors.New("该后台未提供所需能力"), "forbidden")
	}
	req, err := control.NewRequest(o.method, o.args...)
	if err != nil {
		return failed(err, "invalid")
	}
	if o.task || o.method == "operation.get" {
		var op control.Operation
		if o.task {
			op, err = app.Run(ctx, req, o.wait)
		} else {
			op, err = app.Get(ctx, o.args[0].(string), o.wait)
		}
		if err != nil {
			r := failed(err, "execution")
			r.OperationID = op.ID
			if o.method == "operation.get" {
				r.OperationID = o.args[0].(string)
			}
			if r.OperationID != "" && (op.State == "unknown" || op.State == "running" || ctx.Err() != nil) {
				r.Error = control.Failure("pending", "结果待确认，请查询原操作")
				r.Status = "unknown"
			}
			return r
		}
		return output{Status: op.State, OperationID: op.ID, Data: op.Result, Error: op.Error}
	}
	result, err := app.Invoke(ctx, req)
	if err != nil {
		return failed(err, "execution")
	}
	return output{Status: "ok", Data: result}
}

func report(w, errOut io.Writer, o options, res output) int {
	res.Schema = 1
	code := exitCode(res.Error)
	if o.json {
		if err := json.NewEncoder(w).Encode(res); err != nil {
			return 7
		}
		return code
	}
	if res.Error != nil {
		fmt.Fprintln(errOut, res.Error.Message)
		if res.OperationID != "" {
			fmt.Fprintln(errOut, "操作 ID", res.OperationID)
		}
		return code
	}
	if res.OperationID != "" {
		fmt.Fprintln(w, res.Status, res.OperationID)
	}
	if res.Data != nil {
		data, _ := json.Marshal(res.Data)
		if o.method == "status" {
			var v struct {
				Mode, Phase, Strategy string
				Download              float64 `json:"download_bps"`
				Upload                float64 `json:"upload_bps"`
				Connections           int
				Stale                 bool
			}
			if json.Unmarshal(data, &v) == nil {
				notice := ""
				if v.Stale {
					notice = " · 数据已过期"
				}
				fmt.Fprintf(w, "%s · %s · %s   ↓ %.2f MB/s   ↑ %.2f MB/s   %d 个连接%s\n", v.Phase, v.Mode, v.Strategy, v.Download/1e6, v.Upload/1e6, v.Connections, notice)
				return 0
			}
		}
		printer := json.NewEncoder(w)
		printer.SetIndent("", "  ")
		if printer.Encode(res.Data) != nil {
			return 7
		}
	}
	return code
}
func run(ctx context.Context, args []string, w, errOut io.Writer) int {
	o, err := parse(args)
	if err != nil {
		o.json = slices.Contains(args, "--json")
		return report(w, errOut, o, failed(err, "invalid"))
	}
	if o.method == "help" {
		if o.json {
			return report(w, errOut, o, output{Status: "ok", Data: usage})
		}
		fmt.Fprint(w, usage)
		return 0
	}
	client := agentclient.LocalClient()
	if o.watch {
		return watchTraffic(ctx, client, o, w, errOut)
	}
	return report(w, errOut, o, command(ctx, client, o))
}
func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	cancel()
	os.Exit(code)
}
