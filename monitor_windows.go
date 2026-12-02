package main

import (
	"fmt"
	"os"
	"runtime"
	"sort"
	"time"
)

type detail struct {
	PID                       uint32
	Name, Reason, State, Path string
}
type group struct {
	Name          string
	Processes     []detail
	CPU, GiB      float64
	WorkingSetGiB float64
	Managed       int
}
type point struct {
	At       int64
	CPU, GiB float64
	ValidCPU bool
}
type view struct {
	Active           bool
	Quota            quota
	Chrome           chromePolicy
	ChromePreset     string
	ChromeEffective  chromePolicy
	ChromeOverridden bool
	ChromePresets    []chromePresetSpec
	Groups           []group
	History          []point
	Unknown          []detail
	Problem          string
}
type monitor struct {
	view
	before               map[uint32]process
	last                 time.Time
	members              map[uint32]process
	chromeManualOverride bool
}

func (m *monitor) effectiveChrome() (chromePolicy, bool) {
	if m.chromeManualOverride {
		return m.Chrome, false
	}
	return effectiveChromePolicy(m.Chrome, m.Active)
}

func (m *monitor) syncChromeMeta() (chromePolicy, bool) {
	eff, overridden := m.effectiveChrome()
	m.ChromeEffective = eff
	m.ChromeOverridden = overridden
	m.ChromePreset = matchChromePreset(eff)
	m.ChromePresets = chromePresets()
	return eff, overridden
}

func (m *monitor) chromePatterns() []string {
	if len(m.ChromeEffective.DirPatterns) > 0 {
		return m.ChromeEffective.DirPatterns
	}
	if len(m.Chrome.DirPatterns) > 0 {
		return m.Chrome.DirPatterns
	}
	return defaultChromeDirPatterns()
}

func (m *monitor) sample(j *job, ccs ...*chromeController) {
	var cc *chromeController
	if len(ccs) > 0 {
		cc = ccs[0]
	}
	eff, _ := m.syncChromeMeta()
	all, e := snapshotWithPatterns(m.chromePatterns())
	if e != nil {
		m.Problem = e.Error()
		return
	}
	m.Problem = ""
	now := time.Now()
	elapsed := now.Sub(m.last)
	valid := !m.last.IsZero() && elapsed > 0 && elapsed < 12*time.Second
	if !valid {
		m.History = nil
	}
	selected := targets(all, uint32(os.Getpid()))
	known := map[uint32]bool{}
	for _, p := range selected {
		known[p.pid] = true
	}
	// Job membership outlives an exited parent.
	for pid, old := range m.members {
		p, ok := all[pid]
		if !ok || p.birth != old.birth {
			delete(m.members, pid)
			continue
		}
		if !known[pid] {
			p.identity = old.identity
			selected = append(selected, p)
			known[pid] = true
		}
	}
	m.Unknown = nil
	for _, p := range all {
		if !known[p.pid] && candidate(p.name) {
			m.Unknown = append(m.Unknown, detail{p.pid, p.name, "安装身份或父链未确认", "跳过", p.path})
		}
	}
	sort.Slice(m.Unknown, func(i, j int) bool { return m.Unknown[i].PID < m.Unknown[j].PID })

	var chromeProcs []process
	for _, p := range selected {
		if p.identity.App == appPipelineChrome {
			chromeProcs = append(chromeProcs, p)
		}
	}
	var chromeRes map[uint32]chromeProcessResult
	if cc != nil {
		chromeRes = cc.reconcile(chromeProcs, eff)
	}

	stats := map[string]*group{}
	sample := point{At: now.UnixMilli(), ValidCPU: valid}
	for _, p := range selected {
		name := p.identity.App
		g := stats[name]
		if g == nil {
			g = &group{Name: name}
			stats[name] = g
		}
		state := "仅观察"
		if name == appPipelineChrome {
			if eff.Enabled {
				if res, ok := chromeRes[p.pid]; ok {
					if res.State != "" {
						state = res.State
					}
					if res.Managed {
						g.Managed++
					}
				}
			}
		} else if m.Active && j != nil {
			if err := j.attach(p); err != nil {
				state = fmt.Sprintf("未纳入 · %v", err)
			} else {
				state = "已限速"
				g.Managed++
				if m.members == nil {
					m.members = map[uint32]process{}
				}
				m.members[p.pid] = p
			}
		}
		g.Processes = append(g.Processes, detail{p.pid, p.name, p.identity.Evidence, state, p.path})
		gb := float64(p.commit) / (1 << 30)
		ws := float64(p.workingSet) / (1 << 30)
		g.GiB += gb
		g.WorkingSetGiB += ws
		sample.GiB += gb
		if old, ok := m.before[p.pid]; valid && ok && old.birth == p.birth && p.ticks >= old.ticks {
			cpu := float64(p.ticks-old.ticks) * 1e-7 / elapsed.Seconds() * 100 / float64(runtime.NumCPU())
			g.CPU += cpu
			sample.CPU += cpu
		}
	}
	m.Groups = nil
	for _, name := range []string{"Codex", "Claude", "Antigravity", "ChatGPT", appPipelineChrome} {
		if g := stats[name]; g != nil {
			sort.Slice(g.Processes, func(i, j int) bool { return g.Processes[i].PID < g.Processes[j].PID })
			m.Groups = append(m.Groups, *g)
		}
	}
	m.History = append(m.History, sample)
	for len(m.History) > 1 && m.History[0].At < sample.At-60000 {
		m.History = m.History[1:]
	}
	m.last = now
	m.before = all
}

func (m *monitor) trimChrome(cc *chromeController) chromeTrimResult {
	if cc == nil {
		return chromeTrimResult{}
	}
	all, e := snapshotWithPatterns(m.chromePatterns())
	if e != nil {
		m.Problem = e.Error()
		return chromeTrimResult{}
	}
	m.Problem = ""
	var chromeProcs []process
	for _, p := range targets(all, uint32(os.Getpid())) {
		if p.identity.App == appPipelineChrome {
			chromeProcs = append(chromeProcs, p)
		}
	}
	res := cc.trim(chromeProcs)
	for i := range m.Groups {
		if m.Groups[i].Name == appPipelineChrome {
			m.Groups[i].WorkingSetGiB = res.AfterGiB
			break
		}
	}
	return res
}
