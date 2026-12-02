---
name: agent-tray-limit
description: 通过 AgentTrayLimit 的本机 MCP 查看 Windows 上 Codex、Claude、Antigravity、ChatGPT 与流水线 Chrome（PipelineChrome）的进程归属、共享 CPU 与内存配额，按用户要求切换托盘游戏模式或调整流水线 Chrome 免重启后台降权与物理内存释放策略。
---

用户询问“谁在占资源”或“为什么被识别”时，调用 agent_status，返回包含各应用的 detected/limited、privateCommitGiB、workingSetGiB 及当前 chromePolicy。查看某一应用用 agent_processes（app 支持 Codex、Claude、Antigravity、ChatGPT、PipelineChrome 或 unconfirmed），按 total 和 offset 翻页。unconfirmed 列出待核实的进程。使用返回的安装包身份、安装路径规则、--user-data-dir 匹配依据或父 PID 说明归属；detected 是识别数，limited 是当前实际受限数。ValidCPU 为 false 时等下一个采样再报 CPU。

用户要求打游戏时限速，可调用 set_game_mode(enabled=true)，沿用已有共享配额。指定 CPU 或内存时先用 set_cpu_limit 或 set_memory_limit 设置对应项，操作后用 agent_status 回读。整组共享一份额度。CPU 支持 0.01%–100%（两位小数），100% 解除 CPU 限速；内存以 GiB 输入，可使用 6.5 等小数。只有用户要求内存限制时才改变提交内存上限，gib=0 表示不限；触顶可能造成后台任务内存申请失败。用户说“恢复正常”时调用 set_game_mode(enabled=false)，保留其游戏档偏好。

流水线 Chrome（PipelineChrome）与 AI Agent 隔离治理：按 --user-data-dir 关键词（默认 gflow-cli、flowbrowser、ai视频流水线）精准识别流水线 Chrome 及其子进程，绝不误伤日常 Chrome，且绝不对其使用易导致 V8/标签页崩溃的提交内存硬上限，而是免重启采用低内存优先级、低 CPU 优先级、EcoQoS、单进程物理内存工作集上限（可平滑换页不崩页）与独立嵌套子 Job CPU 封顶。按需调用 set_chrome_policy 增量调整策略（可选字段：enabled、memoryPriority 1–5、cpuPriority idle/below_normal/normal、ecoQoS、workingSetMaxMiB 0=不限、hardWorkingSet、cpuPercent 0.01–100 且 100=不限、dirPatterns）；需立即压低其物理内存时调用 trim_chrome_memory，查看返回的 trim（processes、trimmed、beforeGiB、afterGiB、errors）与最新 status。

MCP 工具启动及调用均通过本机 Windows 进程，图表和可视化开关从通知区域的“打开资源面板”进入。
