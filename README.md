# AgentTrayLimit

打游戏时，点击 Windows 右下角的暂停图标，勾选 **游戏模式**。Antigravity、Claude 和 Codex 共用一个 CPU 和提交内存额度。再点一次，立即恢复普通模式。

## 下载和使用

从 [GitHub Releases](https://github.com/lixiangwelding/AgentTrayLimit/releases/latest) 下载 AgentTrayLimit.exe，双击即可。支持 Windows 10/11 x64。图标可能在任务栏的隐藏图标区域。退出入口在菜单底部。

- 初次游戏档为整组 CPU 20%，内存不限。菜单可以更改两项，运行中立即生效。下次启动记住选项，并以普通模式开始。
- CPU 有 10%、20%、35%、50%、75% 五档。一个 Agent 空闲时，其他成员可用剩余额度。
- 提交内存可以选择不限或 4 至 64 GiB 的预设值。到达上限后，新内存申请可能失败并导致应用或构建退出。降低上限不会主动释放已有内存。打游戏只需压低后台计算时，可保留默认内存设置。
- 生效时图标变绿，菜单显示本轮识别并成功纳入的进程数和失败数。悬停可查看首个失败原因。受保护或已有不兼容 Job 的进程可能被 Windows 拒绝。

## 识别范围

Windows Job Object 负责执行统一的硬配额。游戏档每四秒从当前 Windows 会话扫描一次，按可执行文件名（Antigravity.exe、agy.exe、claude.exe、codex.exe）识别客户端，并处理快照中仍能追溯到它们的后代。通过创建时间检查 PID 复用。已纳入成员通常自动将 Job 传给之后创建的子进程。

纯 node.exe 入口的旧版 CLI、通过独立服务启动的工具、WSL 内部工作负载，需要另行识别。程序不读取聊天、命令行或凭据。权限以当前用户为准。

解除配额后 Agent 继续运行。Windows 保留存活进程的 Job 成员关系。再次开启会对仍在组内的成员生效。正常退出先清除 CPU 和内存限制；如果强制结束托盘程序，重新打开可重置同一命名 Job。设置保存在当前用户配置目录下的 AgentTrayLimit/settings.json。

## 构建与验证

```powershell
go test -v ./...
go vet ./...
go build -trimpath -ldflags="-s -w -H=windowsgui" -o AgentTrayLimit.exe .
```

测试使用一次性子进程核对 Windows 配额、第二个进程的内存申请及解除限制后的恢复。

## 设计来源

Go 程序直接调用 Windows API。设计参考 [Process Governor](https://github.com/lowleveldesign/process-governor) 的共享 Job、[win-nice](https://github.com/PHPCraftdream/win-nice) 的进程树限制和 [with-limits](https://github.com/osteele/with-limits) 的后台任务使用场景。原生机制详见 [Microsoft Job Objects](https://learn.microsoft.com/en-us/windows/win32/procthread/job-objects)。

本项目采用 MIT 许可。
