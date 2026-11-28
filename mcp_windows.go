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

func summary(s view) map[string]any {
	apps := []map[string]any{}
	for _, g := range s.Groups {
		apps = append(apps, map[string]any{"name": g.Name, "detected": len(g.Processes), "limited": g.Managed, "cpuPercent": g.CPU, "privateCommitGiB": g.GiB})
	}
	var p point
	if len(s.History) > 0 {
		p = s.History[len(s.History)-1]
	}
	return map[string]any{"gaming": s.Active, "quota": s.Quota, "apps": apps, "sample": p, "unconfirmed": len(s.Unknown)}
}
func mcpServer(call func(context.Context, command) (view, error)) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "AgentTrayLimit", Version: "0.2.0"}, nil)
	run := func(ctx context.Context, c command) (*mcp.CallToolResult, any, error) {
		v, e := call(ctx, c)
		if e != nil {
			return nil, nil, e
		}
		return nil, summary(v), nil
	}
	mcp.AddTool(s, &mcp.Tool{Name: "agent_status", Description: "Read aggregate usage, current limits, and per-app detected/limited counts. First CPU sample may be unavailable (ValidCPU=false)."}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		return run(ctx, command{Action: "inspect"})
	})
	mcp.AddTool(s, &mcp.Tool{Name: "agent_processes", Description: "Read PID, executable, attribution and limit state for one application (Codex, Claude, Antigravity, ChatGPT or unconfirmed). Returns up to 40 rows per offset."}, func(ctx context.Context, _ *mcp.CallToolRequest, in toolInputList) (*mcp.CallToolResult, any, error) {
		v, e := call(ctx, command{Action: "inspect"})
		if e != nil {
			return nil, nil, e
		}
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
	mcp.AddTool(s, &mcp.Tool{Name: "set_game_mode", Description: "Enable or disable shared limits on recognized local agents. Idempotent."}, func(ctx context.Context, _ *mcp.CallToolRequest, in toolInputMode) (*mcp.CallToolResult, any, error) {
		a := "off"
		if in.Enabled {
			a = "on"
		}
		return run(ctx, command{Action: a})
	})
	mcp.AddTool(s, &mcp.Tool{Name: "set_cpu_limit", Description: "Set the group's shared CPU percentage: custom 0.01 to 100, up to two decimal places; 100 removes the CPU cap. Applies immediately when gaming."}, func(ctx context.Context, _ *mcp.CallToolRequest, in toolInputCPU) (*mcp.CallToolResult, any, error) {
		return run(ctx, command{"cpu", in.Percent})
	})
	mcp.AddTool(s, &mcp.Tool{Name: "set_memory_limit", Description: "Set shared commit limit in GiB: custom nonnegative GiB, including fractional values; 0 means unlimited. Allocation may fail at the cap."}, func(ctx context.Context, _ *mcp.CallToolRequest, in toolInputMemory) (*mcp.CallToolResult, any, error) {
		return run(ctx, command{"memory", in.GiB})
	})
	return s
}
func runMCP() error { return mcpServer(trayCall).Run(context.Background(), &mcp.StdioTransport{}) }
