package main

import (
	_ "embed"

	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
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
var chromeWSSteps = []int{0, 256, 384, 512, 768, 1024}
var chromeCPUSteps = []int{100, 10, 20, 35, 50}

type persistedSettings struct {
	quota
	Chrome *chromePolicy `json:"Chrome,omitempty"`
}

func loadSettings() (quota, chromePolicy) {
	q := quota{20, 0}
	c := defaultChromePolicy()
	p, e := configPath()
	if e != nil {
		return q, c
	}
	data, e := os.ReadFile(p)
	if e != nil {
		return q, c
	}
	var ps persistedSettings
	if json.Unmarshal(data, &ps) != nil {
		return q, c
	}
	if ps.quota.validate() == nil {
		q = ps.quota
	}
	if ps.Chrome != nil {
		cand := ps.Chrome.normalized()
		if cand.validate() == nil {
			c = cand
		}
	}
	return q, c
}
func saveSettings(q quota, c chromePolicy) error {
	p, e := configPath()
	if e != nil {
		return e
	}
	if e = os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		return e
	}
	c = c.normalized()
	ps := persistedSettings{quota: q, Chrome: &c}
	data, e := json.Marshal(ps)
	if e != nil {
		return e
	}
	if e = os.WriteFile(p+".tmp", data, 0600); e != nil {
		return e
	}
	return os.Rename(p+".tmp", p)
}
func preferences() quota {
	q, _ := loadSettings()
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

func chromeMemPrioLabel(v uint32) string {
	switch v {
	case 1:
		return "极低 (1)"
	case 2:
		return "低 (2)"
	case 3:
		return "中 (3)"
	case 4:
		return "低于正常 (4)"
	case 5:
		return "正常 (5)"
	default:
		return fmt.Sprintf("%d", v)
	}
}
func chromeCPUPrioLabel(v string) string {
	switch v {
	case "idle":
		return "空闲"
	case "below_normal":
		return "低于正常"
	case "normal":
		return "正常"
	default:
		return v
	}
}

func chromePresetTitle(id string, overridden bool) string {
	name := "自定义"
	switch id {
	case chromePresetBalanced:
		name = "省心低优"
	case chromePresetSaver:
		name = "强力省内存"
	case chromePresetGaming:
		name = "游戏极致让路"
	case chromePresetOff:
		name = "关闭（原速）"
	}
	if overridden {
		return name + "（联动）"
	}
	return name
}
func chromePresetShort(id string) string {
	switch id {
	case chromePresetBalanced:
		return "省心低优"
	case chromePresetSaver:
		return "省内存"
	case chromePresetGaming:
		return "极致让路"
	case chromePresetOff:
		return "原速"
	default:
		return "自定义"
	}
}

type choice struct {
	kind  string
	value float64
	text  string
	item  *systray.MenuItem
}

func tray(j *job, cc *chromeController, closeChrome func(), lease string, resumed bool) {
	q, chrome := loadSettings()
	m := monitor{view: view{Quota: q, Active: resumed, Chrome: chrome}}
	m.syncChromeMeta()
	systray.SetIcon(icon(resumed))
	systray.SetTooltip("AgentTrayLimit · 普通模式")
	openPanel := systray.AddMenuItem("打开资源面板", "查看用量、进程和识别依据")
	toggle := systray.AddMenuItemCheckbox("游戏模式", "整组 Agent 共用配额", resumed)
	status := systray.AddMenuItem("普通模式 · 限制已关闭", "")
	status.Disable()
	systray.AddSeparator()

	choices := make(chan choice)
	var options []choice
	addChoice := func(parent *systray.MenuItem, kind string, v float64, text, label string) {
		c := choice{kind: kind, value: v, text: text, item: parent.AddSubMenuItemCheckbox(label, "", false)}
		options = append(options, c)
		go func() {
			for range c.item.ClickedCh {
				choices <- c
			}
		}()
	}

	chromeMode := systray.AddMenuItem("流水线 Chrome 模式", "一键切换流水线 Chrome 后台治理档位")
	for _, item := range []struct {
		id, label string
	}{
		{chromePresetBalanced, "省心低优（默认）"},
		{chromePresetSaver, "强力省内存"},
		{chromePresetGaming, "游戏极致让路"},
		{chromePresetOff, "关闭（原速）"},
	} {
		addChoice(chromeMode, "chrome-preset", 0, item.id, item.label)
	}
	chromeModeSep := chromeMode.AddSubMenuItem("── 联动设置 ──", "")
	chromeModeSep.Disable()
	chromeGameLink := chromeMode.AddSubMenuItemCheckbox("游戏模式自动切极致让路", "开启游戏模式时自动切入高强度 Chrome 后台让路", chrome.GameModePreset != "none")
	chromeTrim := systray.AddMenuItem("立即压低 Chrome 物理内存", "立即修剪流水线 Chrome 物理工作集")

	chromeAdv := systray.AddMenuItem("Chrome 高级细调", "逐项自定义内存优先级、CPU 优先级、EcoQoS 与上限")
	chromeMemPrio := chromeAdv.AddSubMenuItem("内存优先级", "调整物理页回收优先级")
	for _, item := range []struct {
		v     uint32
		label string
	}{{1, "极低 (1)"}, {2, "低 (2)"}, {3, "中 (3)"}, {5, "正常 (5)"}} {
		addChoice(chromeMemPrio, "chrome-mem-prio", float64(item.v), "", item.label)
	}
	chromeCPUPrio := chromeAdv.AddSubMenuItem("CPU 优先级", "调整进程调度优先级")
	for _, item := range []struct {
		key, label string
	}{{"idle", "空闲 (Idle)"}, {"below_normal", "低于正常"}, {"normal", "正常"}} {
		addChoice(chromeCPUPrio, "chrome-cpu-prio", 0, item.key, item.label)
	}
	chromeEco := chromeAdv.AddSubMenuItemCheckbox("效率模式 (EcoQoS)", "启用 Windows 电源节流降低后台抢占", m.ChromeEffective.EcoQoS)
	chromeWS := chromeAdv.AddSubMenuItem("物理内存上限", "单进程物理工作集上限，不触发提交内存 OOM 崩溃")
	for _, v := range chromeWSSteps {
		label := fmt.Sprintf("%d MiB", v)
		if v == 0 {
			label = "不限"
		}
		addChoice(chromeWS, "chrome-ws", float64(v), "", label)
	}
	editChromeWS := chromeWS.AddSubMenuItem("自定义…", "输入单进程物理内存上限 MiB")
	chromeCPU := chromeAdv.AddSubMenuItem("CPU 上限", "流水线 Chrome 专用 CPU 百分比封顶")
	for _, v := range chromeCPUSteps {
		label := fmt.Sprintf("%d%%", v)
		if v == 100 {
			label = "不限 (100%)"
		}
		addChoice(chromeCPU, "chrome-cpu", float64(v), "", label)
	}
	editChromeCPU := chromeCPU.AddSubMenuItem("自定义…", "输入 Chrome CPU 百分比上限")

	systray.AddSeparator()
	cpu := systray.AddMenuItem("共享 CPU", "")
	mem := systray.AddMenuItem("共享内存", "")
	for _, v := range cpuSteps {
		addChoice(cpu, "cpu", float64(v), "", fmt.Sprintf("%d%%", v))
	}
	for _, v := range memSteps {
		label := fmt.Sprintf("%d GiB", v)
		if v == 0 {
			label = "不限"
		}
		addChoice(mem, "memory", float64(v), "", label)
	}
	editCPU := cpu.AddSubMenuItem("自定义…", "输入 CPU 百分比")
	editMemory := mem.AddSubMenuItem("自定义…", "输入内存 GiB")

	systray.AddSeparator()
	edit := ""
	release := systray.AddMenuItem("解除限制", "停止游戏模式，保留当前配额设置")
	if !resumed {
		release.Disable()
	}
	quit := systray.AddMenuItem("退出托盘", "已纳入的进程继续使用当前配额")
	labels := func() {
		eff, overridden := m.syncChromeMeta()
		cpu.SetTitle(fmt.Sprintf("共享 CPU　%g%%", q.CPU))
		label := "不限"
		if q.MemoryGiB != 0 {
			label = fmt.Sprintf("%g GiB", q.MemoryGiB)
		}
		mem.SetTitle("共享内存　" + label)
		chromeMode.SetTitle("流水线 Chrome 模式　" + chromePresetTitle(m.ChromePreset, overridden))
		if chrome.GameModePreset == chromePresetSaver {
			chromeGameLink.SetTitle("游戏模式自动切强力省内存")
			chromeGameLink.Check()
		} else if chrome.GameModePreset != "none" && chrome.GameModePreset != "" {
			chromeGameLink.SetTitle("游戏模式自动切极致让路")
			chromeGameLink.Check()
		} else {
			chromeGameLink.SetTitle("游戏模式自动切极致让路")
			chromeGameLink.Uncheck()
		}
		if eff.EcoQoS {
			chromeEco.Check()
		} else {
			chromeEco.Uncheck()
		}
		chromeMemPrio.SetTitle("内存优先级　" + chromeMemPrioLabel(eff.MemoryPriority))
		chromeCPUPrio.SetTitle("CPU 优先级　" + chromeCPUPrioLabel(eff.CPUPriority))
		wsLabel := "不限"
		if eff.WorkingSetMaxMiB != 0 {
			wsLabel = fmt.Sprintf("%d MiB", eff.WorkingSetMaxMiB)
		}
		chromeWS.SetTitle("物理内存上限　" + wsLabel)
		cCPULabel := "不限"
		if eff.CPUPercent < 100 {
			cCPULabel = fmt.Sprintf("%g%%", eff.CPUPercent)
		}
		chromeCPU.SetTitle("CPU 上限　" + cCPULabel)
		for _, c := range options {
			var selected bool
			switch c.kind {
			case "cpu":
				selected = c.value == q.CPU
			case "memory":
				selected = c.value == q.MemoryGiB
			case "chrome-preset":
				selected = c.text == m.ChromePreset
			case "chrome-mem-prio":
				selected = uint32(c.value) == eff.MemoryPriority
			case "chrome-cpu-prio":
				selected = c.text == eff.CPUPriority
			case "chrome-ws":
				selected = uint64(c.value) == eff.WorkingSetMaxMiB
			case "chrome-cpu":
				selected = c.value == eff.CPUPercent
			}
			if selected {
				c.item.Check()
			} else {
				c.item.Uncheck()
			}
		}
	}
	labels()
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
		} else if !m.Active && !m.ChromeEffective.Enabled {
			return
		}
		ticker = time.NewTicker(interval)
		ticks = ticker.C
	}
	refresh := func() {
		m.sample(j, cc)
		agentTotal, agentManaged := 0, 0
		chromeTotal, chromeManaged := 0, 0
		chromeWSGiB := 0.0
		for _, g := range m.Groups {
			if g.Name == appPipelineChrome {
				chromeTotal += len(g.Processes)
				chromeManaged += g.Managed
				chromeWSGiB += g.WorkingSetGiB
			} else {
				agentTotal += len(g.Processes)
				agentManaged += g.Managed
			}
		}
		var label string
		if m.Problem != "" {
			label = "扫描失败 · " + m.Problem
		} else {
			var parts []string
			if m.Active {
				parts = append(parts, fmt.Sprintf("游戏模式 %d/%d", agentManaged, agentTotal))
			} else {
				parts = append(parts, fmt.Sprintf("Agent 观察 %d", agentTotal))
			}
			if m.ChromeEffective.Enabled {
				tag := chromePresetShort(m.ChromePreset)
				if chromeTotal > 0 {
					parts = append(parts, fmt.Sprintf("Chrome %s %d/%d (%.1fG)", tag, chromeManaged, chromeTotal, chromeWSGiB))
				} else {
					parts = append(parts, "Chrome "+tag+"待机")
				}
			} else if chromeTotal > 0 {
				parts = append(parts, fmt.Sprintf("Chrome 观察 %d", chromeTotal))
			}
			label = strings.Join(parts, " · ")
		}
		status.SetTitle(label)
		systray.SetTooltip("AgentTrayLimit · " + label)
	}
	change := func(c command) (*chromeTrimResult, error) {
		switch c.Action {
		case "on", "off":
			want := c.Action == "on"
			if want == m.Active {
				return nil, nil
			}
			if want {
				if e := j.apply(q); e != nil {
					return nil, errors.Join(e, j.clear())
				}
				release.Enable()
				toggle.Check()
			} else {
				if e := j.clear(); e != nil {
					return nil, e
				}
				release.Disable()
				toggle.Uncheck()
			}
			m.Active = want
			m.chromeManualOverride = false
			eff, overridden := m.syncChromeMeta()
			systray.SetIcon(icon(want))
			labels()
			refresh()
			schedule()
			if want && overridden && eff.Enabled && cc != nil {
				if _, spec, err := chromePresetPolicy(m.Chrome.GameModePreset, m.Chrome); err == nil && spec.AutoTrim {
					res := m.trimChrome(cc)
					refresh()
					return &res, nil
				}
			}
		case "cpu", "memory", "memory-auto":
			next := q
			if c.Action == "cpu" {
				next.CPU = c.Value
			} else {
				next.MemoryGiB = c.Value
			}
			if e := next.validate(); e != nil {
				return nil, e
			}
			if next == q {
				return nil, nil
			}
			if c.Action != "memory-auto" && next.MemoryGiB != 0 && next.MemoryGiB != q.MemoryGiB && notice("提交内存用尽可能导致应用退出。应用新的整组上限？", 0x34) != 6 {
				return nil, nil
			}
			if m.Active {
				if e := j.apply(next); e != nil {
					return nil, errors.Join(e, j.apply(q))
				}
			}
			q = next
			m.Quota = q
			labels()
			return nil, saveSettings(q, chrome)
		case "chrome-preset":
			next, spec, e := chromePresetPolicy(c.Preset, chrome)
			if e != nil {
				return nil, e
			}
			next = next.normalized()
			if e := next.validate(); e != nil {
				return nil, e
			}
			chrome = next
			m.Chrome = chrome
			if m.Active && next.GameModePreset != "" && next.GameModePreset != "none" {
				m.chromeManualOverride = true
			}
			m.syncChromeMeta()
			labels()
			refresh()
			schedule()
			var trim *chromeTrimResult
			if spec.AutoTrim && cc != nil {
				res := m.trimChrome(cc)
				refresh()
				trim = &res
			}
			if e := saveSettings(q, chrome); e != nil {
				return trim, e
			}
			return trim, nil
		case "chrome-policy":
			if c.Chrome == nil {
				return nil, errors.New("缺少 Chrome 策略参数")
			}
			hasOtherFields := c.Chrome.Enabled != nil ||
				c.Chrome.MemoryPriority != nil ||
				c.Chrome.CPUPriority != nil ||
				c.Chrome.EcoQoS != nil ||
				c.Chrome.WorkingSetMaxMiB != nil ||
				c.Chrome.HardWorkingSet != nil ||
				c.Chrome.CPUPercent != nil ||
				c.Chrome.DirPatterns != nil
			base := chrome
			if hasOtherFields && m.ChromeOverridden {
				base = m.ChromeEffective
			}
			next := base.applyPatch(*c.Chrome)
			if e := next.validate(); e != nil {
				return nil, e
			}
			next = next.normalized()
			prevOverridden := m.ChromeOverridden
			if hasOtherFields && m.Active {
				m.chromeManualOverride = true
			} else if c.Chrome.GameModePreset != nil && (next.GameModePreset == chromePresetGaming || next.GameModePreset == chromePresetSaver) {
				m.chromeManualOverride = false
			}
			chrome = next
			m.Chrome = chrome
			eff, overridden := m.syncChromeMeta()
			labels()
			refresh()
			schedule()
			var trim *chromeTrimResult
			if !prevOverridden && overridden && m.Active && eff.Enabled && cc != nil {
				if _, spec, err := chromePresetPolicy(next.GameModePreset, next); err == nil && spec.AutoTrim {
					res := m.trimChrome(cc)
					refresh()
					trim = &res
				}
			}
			if e := saveSettings(q, chrome); e != nil {
				return trim, e
			}
			return trim, nil
		case "trim-chrome":
			if cc == nil {
				return nil, errors.New("流水线 Chrome 控制器不可用")
			}
			res := m.trimChrome(cc)
			refresh()
			return &res, nil
		case "inspect":
			if time.Since(m.last) > time.Second {
				refresh()
			}
		case "state":
		default:
			return nil, errors.New("未知操作")
		}
		return nil, nil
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
	if resumed || m.ChromeEffective.Enabled {
		refresh()
		schedule()
	}
	if len(os.Args) > 1 && os.Args[1] == "--open" {
		start()
	}
	showTrimStatus := func(prefix string, trim *chromeTrimResult) {
		if trim == nil {
			return
		}
		msg := prefix
		if trim.Processes > 0 {
			msg = fmt.Sprintf("%s：%d/%d 进程 %.2f→%.2f GiB", prefix, trim.Trimmed, trim.Processes, trim.BeforeGiB, trim.AfterGiB)
		} else {
			msg = prefix + "（未检测到流水线 Chrome）"
		}
		status.SetTitle(msg)
		systray.SetTooltip("AgentTrayLimit · " + msg)
	}
	for {
		select {
		case <-editCPU.ClickedCh:
			edit = "cpu"
			start()
		case <-editMemory.ClickedCh:
			edit = "memory"
			start()
		case <-editChromeWS.ClickedCh:
			edit = "chrome-ws"
			start()
		case <-editChromeCPU.ClickedCh:
			edit = "chrome-cpu"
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
			trim, e := change(req.command)
			r := reply{Data: m.view, Trim: trim}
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
			trim, e := change(command{Action: action})
			if e != nil {
				notice(e.Error(), 16)
				continue
			}
			if trim != nil && trim.Processes > 0 {
				showTrimStatus("游戏模式联动 Chrome", trim)
			}
		case <-chromeGameLink.ClickedCh:
			want := chromePresetGaming
			if chrome.GameModePreset != "" && chrome.GameModePreset != "none" {
				want = "none"
			}
			trim, e := change(command{Action: "chrome-policy", Chrome: &chromePolicyPatch{GameModePreset: &want}})
			if e != nil {
				notice(e.Error(), 16)
				continue
			}
			if trim != nil && trim.Processes > 0 {
				showTrimStatus("游戏模式联动 Chrome", trim)
			}
		case <-chromeEco.ClickedCh:
			want := !m.ChromeEffective.EcoQoS
			if _, e := change(command{Action: "chrome-policy", Chrome: &chromePolicyPatch{EcoQoS: &want}}); e != nil {
				notice(e.Error(), 16)
			}
		case <-chromeTrim.ClickedCh:
			trim, e := change(command{Action: "trim-chrome"})
			if e != nil {
				notice(e.Error(), 16)
				continue
			}
			showTrimStatus("已压低 Chrome", trim)
		case c := <-choices:
			var cmd command
			switch c.kind {
			case "cpu", "memory":
				cmd = command{Action: c.kind, Value: c.value}
			case "chrome-preset":
				cmd = command{Action: "chrome-preset", Preset: c.text}
			case "chrome-mem-prio":
				v := uint32(c.value)
				cmd = command{Action: "chrome-policy", Chrome: &chromePolicyPatch{MemoryPriority: &v}}
			case "chrome-cpu-prio":
				v := c.text
				cmd = command{Action: "chrome-policy", Chrome: &chromePolicyPatch{CPUPriority: &v}}
			case "chrome-ws":
				v := uint64(c.value)
				cmd = command{Action: "chrome-policy", Chrome: &chromePolicyPatch{WorkingSetMaxMiB: &v}}
			case "chrome-cpu":
				v := c.value
				cmd = command{Action: "chrome-policy", Chrome: &chromePolicyPatch{CPUPercent: &v}}
			}
			trim, e := change(cmd)
			if e != nil {
				notice(e.Error(), 16)
				continue
			}
			if c.kind == "chrome-preset" && trim != nil && trim.Processes > 0 {
				showTrimStatus("已切"+chromePresetShort(c.text), trim)
			}
		case <-release.ClickedCh:
			if _, e := change(command{Action: "off"}); e != nil {
				notice(e.Error(), 16)
			}
		case <-quit.ClickedCh:
			if m.Active {
				if e := handoff(j, lease); e != nil {
					notice("保留限制失败，托盘继续运行。"+e.Error(), 16)
					continue
				}
			}
			closeChrome()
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
	cc, e := newChromeController()
	if e != nil {
		notice("流水线 Chrome 控制器初始化失败 · "+e.Error(), 48)
	}
	closeChrome := sync.OnceFunc(func() {
		if cc != nil {
			_ = cc.Close()
		}
	})
	defer closeChrome()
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
	systray.Run(func() { tray(j, cc, closeChrome, lease, resumed) }, nil)
}
