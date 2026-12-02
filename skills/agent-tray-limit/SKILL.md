---
name: agent-tray-limit
description: 通过 AgentTrayLimit 的本机 MCP 查看 Windows 上 Codex、Claude、Antigravity、ChatGPT 与流水线 Chrome（PipelineChrome）的进程归属、共享 CPU 与内存配额，按用户要求切换托盘游戏模式、一键切换流水线 Chrome 预置模式或释放物理内存。
---

用户询问“谁在占资源”或“为什么被识别”时，调用 agent_status，返回包含各应用的 detected/limited、privateCommitGiB、workingSetGiB，以及流水线 Chrome 的 chromePolicy（保存的常态策略）、chromePreset（当前生效档位）、chromeEffectivePolicy（当前实际生效策略）、chromeOverriddenByGameMode（是否处于游戏模式自动联动）和 chromePresets（4 档说明）。查看某一应用用 agent_processes（app 支持 Codex、Claude、Antigravity、ChatGPT、PipelineChrome 或 unconfirmed），按 total 和 offset 翻页。unconfirmed 列出待核实的进程。使用返回的安装包身份、安装路径规则、--user-data-dir 匹配依据或父 PID 说明归属；detected 是识别数，limited 是当前实际受限数。ValidCPU 为 false 时等下一个采样再报 CPU。

用户要求打游戏时限速，调用 set_game_mode(enabled=true)，沿用已有共享配额；当 chromePolicy.gameModePreset 为 gaming（默认）或 saver 时，流水线 Chrome 会自动临时切入对应高强度预置并自动 Trim 物理内存（返回中会附带 trim 统计）。指定 AI Agent CPU 或内存时先用 set_cpu_limit 或 set_memory_limit 设置对应项，操作后用 agent_status 回读。整组共享一份额度。CPU 支持 0.01%–100%（两位小数），100% 解除 CPU 限速；内存以 GiB 输入，可使用 6.5 等小数。只有用户要求内存限制时才改变提交内存上限，gib=0 表示不限；触顶可能造成后台任务内存申请失败。用户说“恢复正常”时调用 set_game_mode(enabled=false)，保留游戏档偏好并自动把流水线 Chrome 恢复回常态档位。

流水线 Chrome（PipelineChrome）与 AI Agent 隔离治理：按 --user-data-dir 关键词（默认 gflow-cli、flowbrowser、ai视频流水线）精准识别流水线 Chrome 及其子进程，绝不误伤日常 Chrome，且绝不对其使用易导致 V8/标签页崩溃的提交内存硬上限，而是免重启采用内存优先级、CPU 优先级、EcoQoS、单进程物理内存工作集上限（可平滑换页不崩页）与独立嵌套子 Job CPU 封顶。日常切档优先使用 set_chrome_preset 一键切换 4 档预置：
- balanced（省心低优，默认）：内存优=2、CPU below_normal、EcoQoS、工作集与 CPU 不限；
- saver（强力省内存）：内存优=1、CPU below_normal、EcoQoS、384 MiB 工作集硬上限 + 自动 Trim；
- gaming（游戏极致让路）：内存优=1、CPU idle、EcoQoS、256 MiB 工作集硬上限、CPU≤15% + 自动 Trim；
- off（关闭原速）：暂停治理并全部还原为系统默认。

仅在需要自定义参数、修改 dirPatterns 或调整游戏模式联动（gameModePreset：gaming / saver / none）时调用 set_chrome_policy 增量修改（可选字段：enabled、memoryPriority 1–5、cpuPriority idle/below_normal/normal、ecoQoS、workingSetMaxMiB 0=不限、hardWorkingSet、cpuPercent 0.01–100 且 100=不限、dirPatterns、gameModePreset）。单独压低其物理内存占用时调用 trim_chrome_memory，查看返回的 trim（processes、trimmed、beforeGiB、afterGiB、errors）与最新 status。

MCP 工具启动及调用均通过本机 Windows 进程，图表和一键预置卡片从通知区域的“打开资源面板”进入。
