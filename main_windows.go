package main

import (
	_ "embed"

	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/getlantern/systray"
	"golang.org/x/sys/windows"
)

//go:generate go run github.com/akavel/rsrc@v0.10.2 -arch amd64 -ico assets/gauge.ico -o icon_windows_amd64.syso
//go:embed assets/gauge.ico
var gaugeIcon []byte

//go:embed assets/idle.ico
var idleIcon []byte

func icon(active bool) []byte {
	if active {
		return gaugeIcon
	}
	return idleIcon
}
func notice(message string, flags uint32) int32 {
	title, _ := windows.UTF16PtrFromString("AgentTrayLimit")
	text, _ := windows.UTF16PtrFromString(message)
	v, _ := windows.MessageBox(0, text, title, flags)
	return v
}
func configPath() (string, error) {
	p, e := os.UserConfigDir()
	return filepath.Join(p, "AgentTrayLimit", "settings.json"), e
}

var cpuSteps = []int{10, 20, 35, 50, 75, 100}
var memSteps = []int{0, 4, 8, 12, 16, 24, 32, 48, 64}

func preferences() quota {
	q := quota{20, 0}
	p, e := configPath()
	if e != nil {
		return q
	}
	data, e := os.ReadFile(p)
	if e != nil {
		return q
	}
	var s quota
	if json.Unmarshal(data, &s) == nil && s.validate() == nil {
		return s
	}
	return q
}
func save(q quota) error {
	p, e := configPath()
	if e != nil {
		return e
	}
	if e = os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		return e
	}
	data, e := json.Marshal(q)
	if e != nil {
		return e
	}
	if e = os.WriteFile(p+".tmp", data, 0600); e != nil {
		return e
	}
	return os.Rename(p+".tmp", p)
}

type choice struct {
	kind  string
	value float64
	item  *systray.MenuItem
}

func tray(j *job, lease string, resumed bool) {
	q := preferences()
	systray.SetIcon(icon(resumed))
	systray.SetTooltip("AgentTrayLimit · 普通模式")
	openPanel := systray.AddMenuItem("打开资源面板", "查看用量、进程和识别依据")
	toggle := systray.AddMenuItemCheckbox("游戏模式", "整组 Agent 共用配额", resumed)
	status := systray.AddMenuItem("普通模式 · 限制已关闭", "")
	status.Disable()
	systray.AddSeparator()
	cpu := systray.AddMenuItem("共享 CPU", "")
	mem := systray.AddMenuItem("共享内存", "")
	choices := make(chan choice)
	var options []choice
	add := func(parent *systray.MenuItem, kind string, v int, label string) {
		c := choice{kind, float64(v), parent.AddSubMenuItemCheckbox(label, "", false)}
		options = append(options, c)
		go func() {
			for range c.item.ClickedCh {
				choices <- c
			}
		}()
	}
	for _, v := range cpuSteps {
		add(cpu, "cpu", v, fmt.Sprintf("%d%%", v))
	}
	for _, v := range memSteps {
		label := fmt.Sprintf("%d GiB", v)
		if v == 0 {
			label = "不限"
		}
		add(mem, "memory", v, label)
	}
	systray.AddSeparator()
	editCPU := cpu.AddSubMenuItem("自定义…", "输入 CPU 百分比")
	editMemory := mem.AddSubMenuItem("自定义…", "输入内存 GiB")
	edit := ""
	release := systray.AddMenuItem("解除限制", "停止游戏模式，保留当前配额设置")
	if !resumed {
		release.Disable()
	}
	quit := systray.AddMenuItem("退出托盘", "已纳入的进程继续使用当前配额")
	labels := func() {
		cpu.SetTitle(fmt.Sprintf("共享 CPU　%g%%", q.CPU))
		label := "不限"
		if q.MemoryGiB != 0 {
			label = fmt.Sprintf("%g GiB", q.MemoryGiB)
		}
		mem.SetTitle("共享内存　" + label)
		for _, c := range options {
			selected := c.kind == "cpu" && c.value == q.CPU || c.kind == "memory" && c.value == q.MemoryGiB
			if selected {
				c.item.Check()
			} else {
				c.item.Uncheck()
			}
		}
	}
	labels()
	m := monitor{view: view{Quota: q, Active: resumed}}
	var ticker *time.Ticker
	var ticks <-chan time.Time
	var panel *exec.Cmd
	events := make(chan request)
	ended := make(chan error, 1)
	listener, err := serveLocal(events)
	if err != nil {
		notice("AI 接口不可用 · "+err.Error(), 48)
	} else {
		defer listener.Close()
	}
	schedule := func() {
		if ticker != nil {
			ticker.Stop()
		}
		ticks = nil
		interval := 4 * time.Second
		if panel != nil {
			interval = 2 * time.Second
		} else if !m.Active {
			return
		}
		ticker = time.NewTicker(interval)
		ticks = ticker.C
	}
	refresh := func() {
		m.sample(j)
		total, managed := 0, 0
		for _, g := range m.Groups {
			total += len(g.Processes)
			managed += g.Managed
		}
		label := fmt.Sprintf("观察中 · %d 个进程", total)
		if m.Active {
			label = fmt.Sprintf("已限速 %d / %d 个进程", managed, total)
		}
		if m.Problem != "" {
			label = "扫描失败 · " + m.Problem
		}
		status.SetTitle(label)
		systray.SetTooltip("AgentTrayLimit · " + label)
	}
	change := func(c command) error {
		switch c.Action {
		case "on", "off":
			want := c.Action == "on"
			if want == m.Active {
				return nil
			}
			if want {
				if e := j.apply(q); e != nil {
					return errors.Join(e, j.clear())
				}
				release.Enable()
				toggle.Check()
			} else {
				if e := j.clear(); e != nil {
					return e
				}
				release.Disable()
				toggle.Uncheck()
			}
			m.Active = want
			systray.SetIcon(icon(want))
			refresh()
			schedule()
		case "cpu", "memory", "memory-auto":
			next := q
			if c.Action == "cpu" {
				next.CPU = c.Value
			} else {
				next.MemoryGiB = c.Value
			}
			if e := next.validate(); e != nil {
				return e
			}
			if next == q {
				return nil
			}
			if c.Action != "memory-auto" && next.MemoryGiB != 0 && next.MemoryGiB != q.MemoryGiB && notice("提交内存用尽可能导致应用退出。应用新的整组上限？", 0x34) != 6 {
				return nil
			}
			if m.Active {
				if e := j.apply(next); e != nil {
					return errors.Join(e, j.apply(q))
				}
			}
			q = next
			m.Quota = q
			labels()
			return save(q)
		case "inspect":
			if time.Since(m.last) > time.Second {
				refresh()
			}
		case "state":
		default:
			return errors.New("未知操作")
		}
		return nil
	}
	start := func() {
		if panel != nil {
			focusPanel(panel.Process.Pid)
			return
		}
		refresh()
		var err error
		panel, err = launchPanel(events, ended)
		if err != nil {
			notice(err.Error(), 16)
			return
		}

		schedule()
	}
	if resumed {
		refresh()
		schedule()
	}
	if len(os.Args) > 1 && os.Args[1] == "--open" {
		start()
	}
	for {
		select {
		case <-editCPU.ClickedCh:
			edit = "cpu"
			start()
		case <-editMemory.ClickedCh:
			edit = "memory"
			start()
		case <-openPanel.ClickedCh:
			start()
		case err := <-ended:
			panel = nil

			schedule()
			if err != nil {
				notice("资源面板启动或通信失败。请检查 Microsoft Edge WebView2 Runtime。\n"+err.Error(), 16)
			}
		case req := <-events:
			e := change(req.command)
			r := reply{Data: m.view}
			if req.Action == "state" {
				r.Edit = edit
				edit = ""
			}
			if e != nil {
				r.Error = e.Error()
			}
			req.answer <- r
		case <-ticks:
			refresh()
		case <-toggle.ClickedCh:
			action := "on"
			if m.Active {
				action = "off"
			}
			if e := change(command{Action: action}); e != nil {
				notice(e.Error(), 16)
			}
		case c := <-choices:
			if e := change(command{c.kind, c.value}); e != nil {
				notice(e.Error(), 16)
			}
		case <-release.ClickedCh:
			if e := change(command{Action: "off"}); e != nil {
				notice(e.Error(), 16)
			}
		case <-quit.ClickedCh:
			if m.Active {
				if e := handoff(j, lease); e != nil {
					notice("保留限制失败，托盘继续运行。"+e.Error(), 16)
					continue
				}
			}
			if panel != nil {
				panel.Process.Kill()
			}
			systray.Quit()
			return
		}
	}
}
func main() {
	if len(os.Args) > 1 && os.Args[1] == "--hold-job" {
		if holdJob(os.Args[2:]) != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "--mcp" {
		if e := runMCP(); e != nil {
			fmt.Fprintln(os.Stderr, e)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "--panel-child" {
		runPanel()
		return
	}
	name, _ := windows.UTF16PtrFromString("Local\\AgentTrayLimit.Instance.v1")
	mutex, e := windows.CreateMutex(nil, false, name)
	if mutex != 0 {
		defer windows.CloseHandle(mutex)
	}
	if errors.Is(e, windows.ERROR_ALREADY_EXISTS) {
		return
	}
	if e != nil {
		notice(e.Error(), 16)
		return
	}
	j, e := newJob("Local\\AgentTrayLimit.Group.v1")
	if e != nil {
		notice(e.Error(), 16)
		return
	}
	defer windows.CloseHandle(j.handle)
	lease, e := leaseFile()
	if e != nil {
		notice(e.Error(), 16)
		return
	}
	resumed, e := takeLease(lease)
	if e != nil {
		notice(e.Error(), 16)
		return
	}
	if !resumed {
		if e = j.clear(); e != nil {
			notice(e.Error(), 16)
			return
		}
	}
	systray.Run(func() { tray(j, lease, resumed) }, nil)
}
