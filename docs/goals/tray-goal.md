# AgentTrayLimit 游戏档

## 交付目标
在 Windows 通知区域提供游戏模式开关。Antigravity、Claude 和 Codex 共用一个 Windows Job Object。用户可独立选择 CPU 百分比与提交内存上限，可单独解除限制并保留托盘，退出托盘时保留已纳入进程的配额。只处理当前会话的 Windows 原生进程。

## 基线与权限
个人全新项目 AgentTrayLimit，worktree 模式，主分支 master，基线 1043807dbd27a53b2ab888dc03136a31a49184c2，conversationChangeId 为 agent-tray-v1。初始工作树为空，当前会话负责全部 Go 源码、模块依赖、许可证、README 和本 Goal。绝对路径记录在本机交付回执。companyDlinter=NOT_APPLICABLE。仅使用 Codex 原生能力，禁止经 GPTBridge 或 codex无限转调。用户授权推送此新公开库及发布包。

## 实施顺序
核对 Job Object、进程快照与托盘 API。实现共享上限、进程树识别、失败反馈及恢复。默认启动为普通模式，开启游戏档时再限制；内存用尽可能导致任务失败。无需管理员权限的进程优先，无法附加的进程应可见。具体 Electron 沙盒兼容性以 Windows 实测为准。

## 验收与收口
运行 go test -v ./...、go vet ./...，通过 go build -trimpath -ldflags="-s -w -H=windowsgui" 构建。使用独立测试进程验证同组配额和关闭恢复，核对发布程序启动及 GitHub 可见性和下载文件校验值。只读识别用户会话，不以实际工作任务做限额压力测试。限制恢复失败时报告并允许重试。停止条件为公开仓库、可下载 EXE 和验证回执就绪，或明确记录外部阻塞。回滚可先关闭游戏档，再退出托盘。单协调者发布，记录 commit、版本、SHA-256 和未验证范围。
