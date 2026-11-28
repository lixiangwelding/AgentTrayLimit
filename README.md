# AgentTrayLimit

Windows 通知区域里的 AI 后台资源控制器。勾选「游戏模式」，Codex、Claude、Antigravity 等已识别进程共同使用一个 CPU 与提交内存配额。关闭游戏模式即可恢复日常使用。

## 下载与操作

在 [Releases](https://github.com/lixiangwelding/AgentTrayLimit/releases/latest) 下载 AgentTrayLimit.exe，双击启动。支持 Windows 10/11 x64，图表窗口使用 Microsoft Edge WebView2 Runtime。

- 点击通知区域的仪表图标。游戏模式、共享 CPU、共享内存都可以直接在托盘调整。
- 点击「打开资源面板」可查看最近 60 秒的实测 CPU 和私有提交内存，展开应用可核对 PID、识别依据和配额状态。关闭窗口将释放面板进程，托盘继续工作。命令行参数 `--open` 可在首次启动时同时打开面板。
- CPU 支持常用档位与 **0.01%–100% 的自定义输入**，最多两位小数。100% 会解除本工具的 CPU 限速，仍可单独限制内存。内存支持不限、常用预设与自定义 GiB（例如 6.5）。从托盘子菜单或面板选择「自定义…」即可输入；触及上限可能导致构建分配内存失败。
- 初次配置为 CPU 20%、内存不限。首次启动进入普通模式。重新打开时，若仍保有受限进程，会接回原来的共享配额。游戏模式或打开面板时采样；普通模式下关闭面板后，AI 查询可按需触发采样。

## 识别与测量

程序核对当前 Windows 会话中候选进程的安装包身份、已知安装路径、父进程链和创建时间。例如，属于 OpenAI.Codex 安装包的 ChatGPT.exe 显示为 Codex。已验证的 Claude 安装包与 Antigravity 安装目录分别归类。同名但身份和父链均无法确认的候选显示在「待核实」，仅供观察。包身份用于进程归属判断，路径匹配本身不提供代码签名验证。

后代会继承最近的已识别祖先，包括从 IDE 集成终端手动启动的任务。共享服务、仅以通用 Node 入口启动的独立脚本、WSL 内部进程可能无法归属。程序不采集命令行或对话内容。不同 Windows 安装布局可能需要额外匹配规则。

CPU 按相邻快照中同一进程的用户态和内核态时间差计算，以逻辑处理器数归一化；首个采样显示横线。内存曲线统计识别集合的私有提交量。面板的检测数与成功受限数分开展示。Windows Job Object 负责执行实际共享配额。Windows 可拒绝对受保护进程的附加。点击「解除限制」会恢复整组 CPU 和内存、保留游戏档偏好，托盘继续运行。点击「退出托盘」则关闭界面并停止扫描。游戏模式下，一个隐藏的守护进程持有原 Job 句柄；已纳入进程和继承 Job 的子进程继续受限。所有成员退出后守护进程自动结束。重新打开托盘或调用 MCP 可重新接管并继续扫描。

## AI 控制 · MCP 与 Skill

将同一个 EXE 以 `--mcp` 参数注册为 stdio MCP 服务。AI 工具和托盘使用同一个控制器。首次工具调用可启动托盘。通信使用当前用户 SID 和登录会话专用的本机命名管道。

```powershell
codex mcp add agent-tray-limit -- "C:\Tools\AgentTrayLimit.exe" --mcp
```

Claude Desktop 和 Antigravity 的 MCP 配置可以在现有 `mcpServers` 中加入以下条目，按实际安装位置修改 command。

```json
{
  "mcpServers": {
    "agent-tray-limit": {
      "command": "C:\\Tools\\AgentTrayLimit.exe",
      "args": ["--mcp"]
    }
  }
}
```

将 [agent-tray-limit Skill](skills/agent-tray-limit/SKILL.md) 所在目录复制到客户端的 skills 目录。支持的操作如下。

| 工具 | 用途 |
| --- | --- |
| agent_status | 查询当前模式、共享配额、合计用量及每个应用的识别和限速数量 |
| agent_processes | 按应用或 unconfirmed 分页查询 PID 和归属证据 |
| set_game_mode | 开启或关闭游戏模式 |
| set_cpu_limit | 更改整组 CPU 百分比 |
| set_memory_limit | 更改提交内存上限，0 表示不限 |

## 构建

```powershell
go test -v ./...
go vet ./...
go build -trimpath -buildvcs=false -ldflags="-s -w -H=windowsgui" -o AgentTrayLimit.exe .
```

仓库包含原创仪表图标及 Windows 图标资源。从 ICO 重新生成 EXE 资源可运行 `go generate ./...`。

本项目采用 MIT 许可。共享 Job 设计参考 [Process Governor](https://github.com/lowleveldesign/process-governor)、[win-nice](https://github.com/PHPCraftdream/win-nice) 和 [with-limits](https://github.com/osteele/with-limits)。详见 [Windows Job Objects](https://learn.microsoft.com/en-us/windows/win32/procthread/job-objects)。
