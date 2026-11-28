package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/getlantern/systray"
	"golang.org/x/sys/windows"
)

// A small, two-bar pause symbol stays legible in the notification area.
func icon(active bool) []byte {
	var b bytes.Buffer
	put := func(v any) { binary.Write(&b, binary.LittleEndian, v) }
	put([]uint16{0, 1, 1})
	b.Write([]byte{16, 16, 0, 0})
	put([]uint16{1, 32})
	put([]uint32{1128, 22})
	put([]uint32{40, 16, 32})
	put([]uint16{1, 32})
	put(make([]uint32, 6))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			color := []byte{115, 96, 78, 255}
			if active {
				color = []byte{105, 127, 0, 255}
			}
			if y >= 4 && y <= 11 && (x == 5 || x == 6 || x == 9 || x == 10) {
				color = []byte{255, 255, 255, 255}
			}
			if (x == 0 || x == 15) && (y == 0 || y == 15) {
				color = []byte{0, 0, 0, 0}
			}
			b.Write(color)
		}
	}
	b.Write(make([]byte, 64))
	return b.Bytes()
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

var cpuSteps = []int{10, 20, 35, 50, 75}
var memSteps = []int{0, 4, 8, 12, 16, 24, 32, 48, 64}

func listed(n int, values []int) bool {
	for _, v := range values {
		if n == v {
			return true
		}
	}
	return false
}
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
	if json.Unmarshal(data, &s) == nil && listed(s.CPU, cpuSteps) && listed(s.MemoryGiB, memSteps) {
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
	value int
	item  *systray.MenuItem
}

func tray(j *job) {
	q := preferences()
	systray.SetIcon(icon(false))
	systray.SetTooltip("AgentTrayLimit · 普通模式")
	toggle := systray.AddMenuItemCheckbox("游戏模式", "整组 Agent 共用配额", false)
	status := systray.AddMenuItem("普通模式 · 限制已关闭", "")
	status.Disable()
	systray.AddSeparator()
	cpu := systray.AddMenuItem("共享 CPU", "")
	mem := systray.AddMenuItem("共享内存", "")
	choices := make(chan choice)
	var options []choice
	add := func(parent *systray.MenuItem, kind string, v int, label string) {
		c := choice{kind, v, parent.AddSubMenuItemCheckbox(label, "", false)}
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
	quit := systray.AddMenuItem("退出并解除限制", "")
	labels := func() {
		cpu.SetTitle(fmt.Sprintf("共享 CPU　%d%%", q.CPU))
		label := "不限"
		if q.MemoryGiB != 0 {
			label = fmt.Sprintf("%d GiB", q.MemoryGiB)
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
	var active bool
	var tick *time.Ticker
	var ticks <-chan time.Time
	scan := func() {
		all, e := snapshot()
		if e != nil {
			status.SetTitle("扫描失败 · " + e.Error())
			return
		}
		var ok, failed int
		var first string
		for _, p := range targets(all, uint32(os.Getpid())) {
			e := j.attach(p)
			if e != nil {
				failed++
				if first == "" {
					first = p.name + " · " + e.Error()
				}
			} else {
				ok++
			}
		}
		s := fmt.Sprintf("已纳入 %d 个进程", ok)
		if failed > 0 {
			s += fmt.Sprintf(" · %d 个未纳入", failed)
		}
		status.SetTitle(s)
		systray.SetTooltip("AgentTrayLimit · " + s + " " + first)
	}
	stop := func() bool {
		if e := j.clear(); e != nil {
			notice("解除限制失败，可再次重试。\n"+e.Error(), 16)
			return false
		}
		active = false
		if tick != nil {
			tick.Stop()
			ticks = nil
		}
		toggle.Uncheck()
		systray.SetIcon(icon(false))
		status.SetTitle("普通模式 · 限制已关闭")
		systray.SetTooltip("AgentTrayLimit · 普通模式")
		return true
	}
	for {
		select {
		case <-toggle.ClickedCh:
			if active {
				stop()
				continue
			}
			if e := j.apply(q); e != nil {
				notice(errors.Join(e, j.clear()).Error(), 16)
				continue
			}
			active = true
			toggle.Check()
			systray.SetIcon(icon(true))
			scan()
			tick = time.NewTicker(4 * time.Second)
			ticks = tick.C
		case c := <-choices:
			next := q
			if c.kind == "cpu" {
				next.CPU = c.value
			} else {
				next.MemoryGiB = c.value
			}
			if next == q {
				continue
			}
			if next.MemoryGiB != 0 && next.MemoryGiB != q.MemoryGiB && notice("整组进程共用此提交内存额度。额度用尽可能导致构建失败或 Agent 退出。应用这个设置？", 0x34) != 6 {
				continue
			}
			if active {
				if e := j.apply(next); e != nil {
					rollback := j.apply(q)
					if rollback != nil {
						stop()
					}
					notice(errors.Join(e, rollback).Error(), 16)
					continue
				}
			}
			q = next
			labels()
			if e := save(q); e != nil {
				notice("设置仅在本次生效。\n"+e.Error(), 48)
			}
		case <-ticks:
			scan()
		case <-quit.ClickedCh:
			if stop() {
				systray.Quit()
				return
			}
		}
	}
}
func main() {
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
	if e = j.clear(); e != nil {
		notice(e.Error(), 16)
		return
	}
	systray.Run(func() { tray(j) }, func() { j.clear() })
}
