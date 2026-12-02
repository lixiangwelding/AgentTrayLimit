# AgentTrayLimit

Windows 通知区域里的 AI 后台资源控制器。勾选「游戏模式」，Codex、Claude、Antigravity 等已识别进程共同使用一个 CPU 与提交内存配额；关闭游戏模式即可恢复日常使用。同时内置「流水线 Chrome 免重启后台治理」，默认将匹配的自动化浏览器进程保持在低优先级与效率模式，按需压低物理内存占用而不误伤日常浏览器。

## 下载与操作

在 [Releases](https://github.com/lixiangwelding/AgentTrayLimit/releases/latest) 下载 AgentTrayLimit.exe，双击启动。支持 Windows 10/11 x64，图表窗口使用 Microsoft Edge WebView2 Runtime。

- 点击通知区域的仪表图标。游戏模式、共享 CPU、共享内存以及流水线 Chrome 后台治理都可以直接在托盘调整。
- 点击「打开资源面板」可查看最近 60 秒的实测 CPU 和私有提交内存，展开应用可核对 PID、识别依据和配额状态。关闭窗口将释放面板进程，托盘继续工作。命令行参数 `--open` 可在首次启动时同时打开面板。
- CPU 支持常用档位与 **0.01%–100% 的自定义输入**，最多两位小数。100% 会解除本工具的 CPU 限速，仍可单独限制内存。内存支持不限、常用预设与自定义 GiB（例如 6.5）。从托盘子菜单或面板选择「自定义…」即可输入；触及上限可能导致构建分配内存失败。
- 初次配置为 CPU 20%、内存不限。首次启动进入普通模式。重新打开时，若仍保有受限进程，会接回原来的共享配额。游戏模式、流水线 Chrome 治理开启或打开面板时会按需定时巡检采样；普通模式下关闭面板后，AI 查询也可按需触发采样。

## 流水线 Chrome 免重启后台治理

面向本地自动化/AI 视频流水线拉起的多实例 Chrome（归类为 `PipelineChrome`），无需重启任何运行中的浏览器即可生效，并与 AI Agent 的共享配额完全隔离。托盘菜单与资源面板默认提供 **4 档一键预置模式**（高级参数收进折叠区/子菜单，日常无需逐项微调）：

| 预置 ID | 名称 | 核心策略 | 自动 Trim | 适用场景 |
| --- | --- | --- | --- | --- |
| `balanced` | 省心低优（默认） | 内存优先级 2（低）、CPU `below_normal`、EcoQoS、工作集不限、CPU 不限 | 否 | 后台常驻挂机不卡前台 |
| `saver` | 强力省内存 | 内存优先级 1（极低）、CPU `below_normal`、EcoQoS、单进程工作集硬上限 384 MiB、CPU 不限 | 是 | 物理内存吃紧、批量释放内存 |
| `gaming` | 游戏极致让路 | 内存优先级 1（极低）、CPU `idle`、EcoQoS、单进程工作集硬上限 256 MiB、CPU ≤ 15% | 是 | 打游戏或高负载前台极致让路 |
| `off` | 关闭（原速） | 暂停 Chrome 降权，全部还原为系统默认（内存优先级 5、CPU `normal`、关闭 EcoQoS、解除上限） | 否 | 临时需要流水线 Chrome 满速运行 |

- **游戏模式自动联动（`gameModePreset`）**：默认开启游戏模式联动（`gameModePreset="gaming"`，可改为 `saver` 或 `none`）。勾选「游戏模式」时，流水线 Chrome 自动临时切入对应高强度预置并执行一次物理内存释放；关闭游戏模式后自动恢复回用户保存的常态档位（如「省心低优」）。若游戏模式期间手动切档或微调细项，本次以手动选择为准，下次开关游戏模式自动恢复联动。
- **默认后台低优 + 定时巡检**：启动后默认运行在「省心低优」（独立于游戏模式），并定时巡检新开进程及被浏览器自身改回的优先级；切至「关闭（原速）」时将已托管进程完整还原为正常优先级。
- **按 `--user-data-dir` 精准隔离**：通过只读检查 `chrome.exe` 启动参数中的 `--user-data-dir` 关键词（默认匹配 `gflow-cli`、`flowbrowser`、`ai视频流水线`，支持自定义）识别流水线主进程，并由其渲染器、GPU、工具等全部子进程自动继承归属；日常浏览用的普通 Chrome 不会被匹配，也不会误报进「待核实」列表。
- **物理内存工作集上限与一键释放（防崩页）**：**绝不对 Chrome 施加易引发 V8 OOM / 标签页崩溃的提交内存硬上限（`JOB_OBJECT_LIMIT_JOB_MEMORY`）**；而是通过降低内存优先级、按需设置单进程物理内存工作集上限（`workingSetMaxMiB`，支持硬/软工作集上限，0 表示不限）以及「立即压低 Chrome 物理内存」（Working Set Trim）让闲置页平滑换出，在不崩页的前提下释放物理内存。
- **沙箱子进程透明支持 CPU 百分比封顶**：可选配置 `0.01%–100%` 的 CPU 上限（100% 表示不限）。对于已运行在 Chrome 自身沙箱 Job 中的子进程，自动透明回退为每进程独立嵌套子 Job 施加 CPU 封顶，免重启即可生效并在解除或退出时自动释放句柄。

## 识别与测量

程序核对当前 Windows 会话中候选进程的安装包身份、已知安装路径、父进程链和创建时间。例如，属于 OpenAI.Codex 安装包的 ChatGPT.exe 显示为 Codex。已验证的 Claude 安装包与 Antigravity 安装目录分别归类。同名但身份和父链均无法确认的候选显示在「待核实」，仅供观察。包身份用于进程归属判断，路径匹配本身不提供代码签名验证。

后代会继承最近的已识别祖先，包括从 IDE 集成终端手动启动的任务。共享服务、仅以通用 Node 入口启动的独立脚本、WSL 内部进程可能无法归属。程序不采集对话内容；仅对 `chrome.exe` 按需只读核对 `--user-data-dir` 关键词以区分流水线 Chrome 与日常浏览器。不同 Windows 安装布局可能需要额外匹配规则。

CPU 按相邻快照中同一进程的用户态和内核态时间差计算，以逻辑处理器数归一化；首个采样显示横线。内存统计同时跟踪各应用的私有提交量与物理工作集内存。面板的检测数与成功受限数分开展示。Windows Job Object 负责执行 AI Agent 的实际共享配额；流水线 Chrome 由独立的优先级/工作集与专用嵌套 Job 控制器治理，不加入 Agent 提交内存 Job。Windows 可拒绝对受保护进程的附加。点击「解除限制」会恢复 Agent 整组 CPU 和内存、保留游戏档偏好，托盘继续运行。点击「退出托盘」则关闭界面并停止扫描。游戏模式下，一个隐藏的守护进程持有原 Job 句柄；已纳入进程和继承 Job 的子进程继续受限。所有成员退出后守护进程自动结束。重新打开托盘或调用 MCP 可重新接管并继续扫描。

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
| agent_status | 查询当前模式、共享配额、流水线 Chrome 当前档位与生效策略（`chromePreset` / `chromePolicy` / `chromeEffectivePolicy` / `chromeOverriddenByGameMode` / `chromePresets`）、合计用量及每个应用的识别/限速数与私有提交/物理工作集内存 |
| agent_processes | 按应用（`Codex`、`Claude`、`Antigravity`、`ChatGPT`、`PipelineChrome`）或 `unconfirmed` 分页查询 PID 和归属证据 |
| set_game_mode | 开启或关闭 AI Agent 游戏模式；开启时按 `gameModePreset` 自动联动流水线 Chrome 预置并在触发自动 Trim 时附带释放统计，关闭时恢复常态档位 |
| set_cpu_limit | 更改 AI Agent 整组 CPU 百分比 |
| set_memory_limit | 更改 AI Agent 共享提交内存上限，0 表示不限 |
| set_chrome_preset | 一键切换流水线 Chrome 4 档预置模式（`balanced` / `saver` / `gaming` / `off`），`saver` 与 `gaming` 自动触发物理内存 Trim 并返回释放统计 |
| set_chrome_policy | 高级细调流水线 Chrome 免重启治理策略（开关、内存优先级 1–5、CPU 优先级、EcoQoS、单进程物理内存上限 MiB、硬/软上限、CPU 百分比上限、`--user-data-dir` 关键词、游戏模式联动 `gameModePreset`） |
| trim_chrome_memory | 立即压低所有已识别流水线 Chrome 进程的物理内存工作集（不重启进程、不影响日常 Chrome），返回释放统计与最新状态 |

## 构建

```powershell
go test -v ./...
go vet ./...
go build -trimpath -buildvcs=false -ldflags="-s -w -H=windowsgui" -o AgentTrayLimit.exe .
```

仓库包含原创仪表图标及 Windows 图标资源。从 ICO 重新生成 EXE 资源可运行 `go generate ./...`。

本项目采用 MIT 许可。共享 Job 设计参考 [Process Governor](https://github.com/lowleveldesign/process-governor)、[win-nice](https://github.com/PHPCraftdream/win-nice) 和 [with-limits](https://github.com/osteele/with-limits)。详见 [Windows Job Objects](https://learn.microsoft.com/en-us/windows/win32/procthread/job-objects)。
