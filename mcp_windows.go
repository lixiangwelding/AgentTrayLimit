package main

import (
	"context"
	"fmt"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type toolInputMode struct {
	Enabled bool `json:"enabled"`
}
type toolInputCPU struct {
	Percent float64 `json:"percent"`
}
type toolInputMemory struct {
	GiB float64 `json:"gib"`
}
type toolInputList struct {
	App    string `json:"app"`
	Offset int    `json:"offset,omitempty"`
}
type toolInputChromePreset struct {
	Preset string `json:"preset"`
}

func summary(s view) map[string]any {
	apps := []map[string]any{}
	for _, g := range s.Groups {
		apps = append(apps, map[string]any{
			"name":             g.Name,
			"detected":         len(g.Processes),
			"limited":          g.Managed,
			"cpuPercent":       g.CPU,
			"privateCommitGiB": g.GiB,
			"workingSetGiB":    g.WorkingSetGiB,
		})
	}
	var p point
	if len(s.History) > 0 {
		p = s.History[len(s.History)-1]
	}
	return map[string]any{
		"gaming":                     s.Active,
		"quota":                      s.Quota,
		"chromePolicy":               s.Chrome,
		"chromePreset":               s.ChromePreset,
		"chromeEffectivePolicy":      s.ChromeEffective,
		"chromeOverriddenByGameMode": s.ChromeOverridden,
		"chromePresets":              s.ChromePresets,
		"apps":                       apps,
		"sample":                     p,
		"unconfirmed":                len(s.Unknown),
	}
}
func mcpServer(call func(context.Context, command) (reply, error)) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "AgentTrayLimit", Version: "0.4.0"}, nil)
	run := func(ctx context.Context, c command) (*mcp.CallToolResult, any, error) {
		r, e := call(ctx, c)
		if e != nil {
			return nil, nil, e
		}
		return nil, summary(r.Data), nil
	}
	mcp.AddTool(s, &mcp.Tool{Name: "agent_status", Description: "Read aggregate usage, current limits, pipeline Chrome saved/effective policy and preset state, and per-app detected/limited counts (with private commit and physical working set GiB). First CPU sample may be unavailable (ValidCPU=false)."}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		return run(ctx, command{Action: "inspect"})
	})
	mcp.AddTool(s, &mcp.Tool{Name: "agent_processes", Description: "Read PID, executable, attribution and limit state for one application (Codex, Claude, Antigravity, ChatGPT, PipelineChrome or unconfirmed). Returns up to 40 rows per offset."}, func(ctx context.Context, _ *mcp.CallToolRequest, in toolInputList) (*mcp.CallToolResult, any, error) {
		r, e := call(ctx, command{Action: "inspect"})
		if e != nil {
			return nil, nil, e
		}
		v := r.Data
		var rows []detail
		ok := false
		if in.App == "unconfirmed" {
			rows = v.Unknown
			ok = true
		} else {
			for _, g := range v.Groups {
				if g.Name == in.App {
					rows = g.Processes
					ok = true
					break
				}
			}
		}
		if !ok || in.Offset < 0 || in.Offset > len(rows) {
			return nil, nil, fmt.Errorf("应用或 offset 无效，请先查看 agent_status")
		}
		end := min(len(rows), in.Offset+40)
		return nil, map[string]any{"total": len(rows), "offset": in.Offset, "rows": rows[in.Offset:end]}, nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "set_game_mode", Description: "Enable or disable shared limits on recognized local agents. Idempotent. When enabled and chromePolicy.gameModePreset is gaming or saver, pipeline Chrome automatically switches to that preset (auto-trimming physical memory and attaching trim stats when triggered); disabling restores the saved Chrome policy."}, func(ctx context.Context, _ *mcp.CallToolRequest, in toolInputMode) (*mcp.CallToolResult, any, error) {
		a := "off"
		if in.Enabled {
			a = "on"
		}
		r, e := call(ctx, command{Action: a})
		if e != nil {
			return nil, nil, e
		}
		out := summary(r.Data)
		if r.Trim != nil {
			out["trim"] = r.Trim
		}
		return nil, out, nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "set_cpu_limit", Description: "Set the group's shared CPU percentage: custom 0.01 to 100, up to two decimal places; 100 removes the CPU cap. Applies immediately when gaming."}, func(ctx context.Context, _ *mcp.CallToolRequest, in toolInputCPU) (*mcp.CallToolResult, any, error) {
		return run(ctx, command{Action: "cpu", Value: in.Percent})
	})
	mcp.AddTool(s, &mcp.Tool{Name: "set_memory_limit", Description: "Set shared commit limit in GiB: custom nonnegative GiB, including fractional values; 0 means unlimited. Allocation may fail at the cap."}, func(ctx context.Context, _ *mcp.CallToolRequest, in toolInputMemory) (*mcp.CallToolResult, any, error) {
		return run(ctx, command{Action: "memory", Value: in.GiB})
	})
	mcp.AddTool(s, &mcp.Tool{Name: "set_chrome_preset", Description: "Switch pipeline Chrome (PipelineChrome) to a one-click preset without restarting Chrome, returning preset, optional trim stats, and updated status. Presets: balanced (省心低优: MemoryPriority=2, below_normal, EcoQoS, unlimited working set, CPU 100%), saver (强力省内存: MemoryPriority=1, below_normal, EcoQoS, 384 MiB hard working set cap + auto-trim), gaming (游戏极致让路: MemoryPriority=1, idle, EcoQoS, 256 MiB hard working set cap, CPU<=15% + auto-trim), off (关闭原速: pause governance and restore system defaults)."}, func(ctx context.Context, _ *mcp.CallToolRequest, in toolInputChromePreset) (*mcp.CallToolResult, any, error) {
		r, e := call(ctx, command{Action: "chrome-preset", Preset: in.Preset})
		if e != nil {
			return nil, nil, e
		}
		return nil, map[string]any{"preset": r.Data.ChromePreset, "trim": r.Trim, "status": summary(r.Data)}, nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "set_chrome_policy", Description: "Patch live pipeline Chrome (PipelineChrome) background governance policy without restarting Chrome and return updated status. Optional fields: enabled (bool switch), memoryPriority (1-5: 1=VeryLow, 2=Low, 3=Medium, 4=BelowNormal, 5=Normal), cpuPriority (idle, below_normal, normal), ecoQoS (bool Efficiency Mode), workingSetMaxMiB (per-process physical working set cap in MiB; 0=unlimited, avoids commit OOM tab crashes), hardWorkingSet (bool, hard vs soft working set cap), cpuPercent (0.01-100 up to two decimals; 100=unlimited), dirPatterns (string[] matched against --user-data-dir to isolate pipeline Chrome from normal browsing), gameModePreset (gaming, saver, or none; default gaming — auto-switch pipeline Chrome to this preset while Game Mode is active)."}, func(ctx context.Context, _ *mcp.CallToolRequest, in chromePolicyPatch) (*mcp.CallToolResult, any, error) {
		patch := in
		return run(ctx, command{Action: "chrome-policy", Chrome: &patch})
	})
	mcp.AddTool(s, &mcp.Tool{Name: "trim_chrome_memory", Description: "Immediately trim physical working set memory of all recognized PipelineChrome processes without restarting them (does not touch normal Chrome). Returns trim statistics and updated status."}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		r, e := call(ctx, command{Action: "trim-chrome"})
		if e != nil {
			return nil, nil, e
		}
		return nil, map[string]any{"trim": r.Trim, "status": summary(r.Data)}, nil
	})
	return s
}
func runMCP() error { return mcpServer(trayCallReply).Run(context.Background(), &mcp.StdioTransport{}) }
