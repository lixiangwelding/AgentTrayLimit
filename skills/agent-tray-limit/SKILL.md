---
name: agent-tray-limit
description: 通过 AgentTrayLimit 的本机 MCP 查看 Windows 上 Codex、Claude、Antigravity 和 ChatGPT 的进程归属、共享 CPU 与提交内存配额，按用户要求切换托盘游戏模式。
---

用户询问“谁在占资源”或“为什么被识别”时，调用 agent_status。查看某一应用用 agent_processes，按 total 和 offset 翻页。unconfirmed 列出待核实的进程。使用返回的安装包身份、安装路径规则或父 PID 说明归属；detected 是识别数，limited 是当前实际受限数。ValidCPU 为 false 时等下一个采样再报 CPU。

用户要求打游戏时限速，可调用 set_game_mode(enabled=true)，沿用已有共享配额。指定 CPU 或内存时先用 set_cpu_limit 或 set_memory_limit 设置对应项，操作后用 agent_status 回读。整组共享一份额度。CPU 支持 0.01%–100%（两位小数），100% 解除 CPU 限速；内存以 GiB 输入，可使用 6.5 等小数。只有用户要求内存限制时才改变提交内存上限，gib=0 表示不限；触顶可能造成后台任务内存申请失败。

用户说“恢复正常”时调用 set_game_mode(enabled=false)，保留其游戏档偏好。MCP 工具启动及调用均通过本机 Windows 进程，图表从通知区域的“打开资源面板”进入。
