# 可选的 HypoMux MCP 工具

只需要脚本自动化时，使用随应用分发的 [CLI](../hypomux-cli/README.md) 即可。支持 MCP 的外部客户端还可以按需启动这个单独的工具，读取本机后台的状态。桌面端没有内置模型、聊天界面、API 密钥配置或 MCP 监听端口。

## 构建和接入

在仓库根目录运行以下命令。此目标单独构建，常规 Windows 安装包不含这个程序。

```powershell
go -C desktop build -trimpath -buildvcs=false -ldflags="-s -w" -o bin/hypomux-mcp.exe ./cmd/hypomux-mcp
```

在 `desktop` 目录也可以运行 `wails3 task mcp`。客户端与 `hypomux.exe` 必须位于同一目录、同一用户会话。请使用相同版本的程序，先正常启动后台，再把工具的绝对路径配置给外部宿主。使用 `mcpServers` 配置格式的宿主可以参考下面的示例并按实际目录替换路径。

单独运行 `hypomux-mcp --help` 或 `hypomux-mcp --version` 可离线查询用法和工具版本。宿主以空参数启动 stdio 会话。

```json
{
  "mcpServers": {
    "hypomux": {
      "command": "C:\\Apps\\HypoMux\\hypomux-mcp.exe",
      "args": []
    }
  }
}
```

## 能力与数据边界

| 工具 | 返回值 |
| --- | --- |
| `hypomux_status` | 会话状态、模式、调度、收发速率、总连接数、累计字节与采样时间 |
| `hypomux_links` | 当前后台实例的匿名链路 ID、类型、聚合成员资格、出口权限、权重、速率和连接数 |

两项工具均不接收参数。接口不返回 IP、设备名、GUID、域名、进程路径、订阅地址或热点凭据。外部宿主可以处理查询结果，请只配置你信任的客户端。关闭「设置 → 高级 → 允许外部工具连接」会一并禁止 CLI 和 MCP 查询，并撤销正在等待确认的请求。已接受的网络操作按原事务收尾。

实现遵循 MCP 的 [stdio 传输](https://modelcontextprotocol.io/specification/2025-11-25/basic/transports)、[会话协商](https://modelcontextprotocol.io/specification/2025-11-25/basic/lifecycle)和[工具发现与调用](https://modelcontextprotocol.io/specification/2025-11-25/server/tools)。标准输入输出使用逐行 JSON-RPC，关闭标准输入即可结束工具进程。后台不可用时，工具返回明确的失败结果，不会启动 Agent 或更改网络。
