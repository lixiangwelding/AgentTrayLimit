package main

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	chromeSharedJobName = "Local\\AgentTrayLimit.Chrome.v1"

	chromePresetBalanced = "balanced"
	chromePresetSaver    = "saver"
	chromePresetGaming   = "gaming"
	chromePresetOff      = "off"
	chromePresetCustom   = "custom"

	processMemoryPriorityClass  = 0
	processPowerThrottlingClass = 4

	processPowerThrottlingCurrentVersion = 1
	processPowerThrottlingExecutionSpeed = 1

	memoryPriorityVeryLow     uint32 = 1
	memoryPriorityLow         uint32 = 2
	memoryPriorityMedium      uint32 = 3
	memoryPriorityBelowNormal uint32 = 4
	memoryPriorityNormal      uint32 = 5

	chromeWorkingSetMinMiB uint64 = 32
	chromeWorkingSetMaxMiB uint64 = 262144
)

var (
	errProcessReplaced = errors.New("进程已更换")

	kernel32DLL                    = windows.NewLazySystemDLL("kernel32.dll")
	procGetProcessInformation      = kernel32DLL.NewProc("GetProcessInformation")
	procSetProcessInformation      = kernel32DLL.NewProc("SetProcessInformation")
	procGetProcessWorkingSetSizeEx = kernel32DLL.NewProc("GetProcessWorkingSetSizeEx")
	procK32GetProcessMemoryInfo    = kernel32DLL.NewProc("K32GetProcessMemoryInfo")
)

type memoryPriorityInfo struct {
	MemoryPriority uint32
}

type processPowerThrottlingState struct {
	Version     uint32
	ControlMask uint32
	StateMask   uint32
}

type processMemoryCounters struct {
	CB                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
}

type chromePresetSpec struct {
	ID               string  `json:"id"`
	Name             string  `json:"name"`
	Summary          string  `json:"summary"`
	AutoTrim         bool    `json:"autoTrim"`
	Enabled          bool    `json:"enabled"`
	MemoryPriority   uint32  `json:"memoryPriority"`
	CPUPriority      string  `json:"cpuPriority"`
	EcoQoS           bool    `json:"ecoQoS"`
	WorkingSetMaxMiB uint64  `json:"workingSetMaxMiB"`
	HardWorkingSet   bool    `json:"hardWorkingSet"`
	CPUPercent       float64 `json:"cpuPercent"`
}

type chromePolicy struct {
	Enabled          bool     `json:"enabled"`
	MemoryPriority   uint32   `json:"memoryPriority"`   // 1=极低(VeryLow), 2=低(Low), 3=中(Medium), 4=低于正常, 5=正常
	CPUPriority      string   `json:"cpuPriority"`      // "idle", "below_normal", "normal"
	EcoQoS           bool     `json:"ecoQoS"`           // ProcessPowerThrottling EXECUTION_SPEED
	WorkingSetMaxMiB uint64   `json:"workingSetMaxMiB"` // 0=不限工作集；>0 为单进程物理内存上限 MiB
	HardWorkingSet   bool     `json:"hardWorkingSet"`   // true=QUOTA_LIMITS_HARDWS_MAX_ENABLE, false=软上限
	CPUPercent       float64  `json:"cpuPercent"`       // 0.01..100，100 表示不限 CPU 百分比
	DirPatterns      []string `json:"dirPatterns,omitempty"`
	GameModePreset   string   `json:"gameModePreset,omitempty"` // "gaming" | "saver" | "none"
}

type chromePolicyPatch struct {
	Enabled          *bool     `json:"enabled,omitempty"`
	MemoryPriority   *uint32   `json:"memoryPriority,omitempty"`
	CPUPriority      *string   `json:"cpuPriority,omitempty"`
	EcoQoS           *bool     `json:"ecoQoS,omitempty"`
	WorkingSetMaxMiB *uint64   `json:"workingSetMaxMiB,omitempty"`
	HardWorkingSet   *bool     `json:"hardWorkingSet,omitempty"`
	CPUPercent       *float64  `json:"cpuPercent,omitempty"`
	DirPatterns      *[]string `json:"dirPatterns,omitempty"`
	GameModePreset   *string   `json:"gameModePreset,omitempty"`
}

type chromeProcessResult struct {
	Managed    bool
	CPULimited bool
	State      string
}

type chromeTrimResult struct {
	Processes int     `json:"processes"`
	Trimmed   int     `json:"trimmed"`
	BeforeGiB float64 `json:"beforeGiB"`
	AfterGiB  float64 `json:"afterGiB"`
	Errors    int     `json:"errors"`
}

func chromePresets() []chromePresetSpec {
	return []chromePresetSpec{
		{
			ID:               chromePresetBalanced,
			Name:             "省心低优",
			Summary:          "低内存/CPU 优先级 + EcoQoS，挂机不卡前台",
			AutoTrim:         false,
			Enabled:          true,
			MemoryPriority:   memoryPriorityLow,
			CPUPriority:      "below_normal",
			EcoQoS:           true,
			WorkingSetMaxMiB: 0,
			HardWorkingSet:   true,
			CPUPercent:       100,
		},
		{
			ID:               chromePresetSaver,
			Name:             "强力省内存",
			Summary:          "极低内存优先级 + 384 MiB 工作集硬上限 + 自动压内存",
			AutoTrim:         true,
			Enabled:          true,
			MemoryPriority:   memoryPriorityVeryLow,
			CPUPriority:      "below_normal",
			EcoQoS:           true,
			WorkingSetMaxMiB: 384,
			HardWorkingSet:   true,
			CPUPercent:       100,
		},
		{
			ID:               chromePresetGaming,
			Name:             "游戏极致让路",
			Summary:          "极低内存 + Idle + EcoQoS + 256 MiB 上限 + CPU≤15%",
			AutoTrim:         true,
			Enabled:          true,
			MemoryPriority:   memoryPriorityVeryLow,
			CPUPriority:      "idle",
			EcoQoS:           true,
			WorkingSetMaxMiB: 256,
			HardWorkingSet:   true,
			CPUPercent:       15,
		},
		{
			ID:               chromePresetOff,
			Name:             "关闭（原速）",
			Summary:          "暂停 Chrome 降权，全部还原为系统默认",
			AutoTrim:         false,
			Enabled:          false,
			MemoryPriority:   memoryPriorityNormal,
			CPUPriority:      "normal",
			EcoQoS:           false,
			WorkingSetMaxMiB: 0,
			HardWorkingSet:   false,
			CPUPercent:       100,
		},
	}
}

func chromePresetPolicy(id string, base chromePolicy) (chromePolicy, chromePresetSpec, error) {
	normID := strings.ToLower(strings.TrimSpace(id))
	for _, spec := range chromePresets() {
		if spec.ID == normID {
			baseNorm := base.normalized()
			pol := chromePolicy{
				Enabled:          spec.Enabled,
				MemoryPriority:   spec.MemoryPriority,
				CPUPriority:      spec.CPUPriority,
				EcoQoS:           spec.EcoQoS,
				WorkingSetMaxMiB: spec.WorkingSetMaxMiB,
				HardWorkingSet:   spec.HardWorkingSet,
				CPUPercent:       spec.CPUPercent,
				DirPatterns:      baseNorm.DirPatterns,
				GameModePreset:   baseNorm.GameModePreset,
			}
			return pol, spec, nil
		}
	}
	return chromePolicy{}, chromePresetSpec{}, fmt.Errorf("未知 Chrome 预置模式 %q，仅支持 balanced、saver、gaming 或 off", id)
}

func matchChromePreset(p chromePolicy) string {
	if !p.Enabled {
		return chromePresetOff
	}
	norm := p.normalized()
	for _, spec := range chromePresets() {
		if !spec.Enabled {
			continue
		}
		if norm.MemoryPriority != spec.MemoryPriority ||
			norm.CPUPriority != spec.CPUPriority ||
			norm.EcoQoS != spec.EcoQoS ||
			norm.WorkingSetMaxMiB != spec.WorkingSetMaxMiB ||
			math.Abs(norm.CPUPercent-spec.CPUPercent) > 1e-8 {
			continue
		}
		if norm.WorkingSetMaxMiB > 0 && norm.HardWorkingSet != spec.HardWorkingSet {
			continue
		}
		return spec.ID
	}
	return chromePresetCustom
}

func effectiveChromePolicy(saved chromePolicy, gaming bool) (chromePolicy, bool) {
	mode := strings.ToLower(strings.TrimSpace(saved.GameModePreset))
	if !gaming || mode == "" || mode == "none" {
		return saved, false
	}
	if mode != chromePresetGaming && mode != chromePresetSaver {
		return saved, false
	}
	eff, _, err := chromePresetPolicy(mode, saved)
	if err != nil {
		return saved, false
	}
	return eff, true
}

func defaultChromeDirPatterns() []string {
	return []string{"gflow-cli", "flowbrowser", "ai视频流水线"}
}

func cleanChromeDirPatterns(patterns []string) []string {
	var cleaned []string
	seen := map[string]bool{}
	for _, raw := range patterns {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		key := strings.ToLower(s)
		if seen[key] {
			continue
		}
		seen[key] = true
		cleaned = append(cleaned, s)
	}
	if len(cleaned) == 0 {
		return defaultChromeDirPatterns()
	}
	return cleaned
}

func defaultChromePolicy() chromePolicy {
	return chromePolicy{
		Enabled:          true,
		MemoryPriority:   memoryPriorityLow,
		CPUPriority:      "below_normal",
		EcoQoS:           true,
		WorkingSetMaxMiB: 0,
		HardWorkingSet:   true,
		CPUPercent:       100,
		DirPatterns:      defaultChromeDirPatterns(),
		GameModePreset:   chromePresetGaming,
	}
}

func (p chromePolicy) normalized() chromePolicy {
	out := p
	if out.MemoryPriority == 0 {
		out.MemoryPriority = memoryPriorityLow
	}
	out.CPUPriority = strings.ToLower(strings.TrimSpace(out.CPUPriority))
	if out.CPUPriority == "" {
		out.CPUPriority = "below_normal"
	}
	if out.CPUPercent == 0 {
		out.CPUPercent = 100
	}
	out.DirPatterns = cleanChromeDirPatterns(out.DirPatterns)
	out.GameModePreset = strings.ToLower(strings.TrimSpace(out.GameModePreset))
	if out.GameModePreset == "" {
		out.GameModePreset = chromePresetGaming
	}
	return out
}

func (p chromePolicy) validate() error {
	if p.MemoryPriority < memoryPriorityVeryLow || p.MemoryPriority > memoryPriorityNormal {
		return errors.New("Chrome 内存优先级请输入 1–5")
	}
	switch p.CPUPriority {
	case "idle", "below_normal", "normal":
	default:
		return errors.New("Chrome CPU 优先级仅支持 idle、below_normal 或 normal")
	}
	if !(p.CPUPercent >= 0.01 && p.CPUPercent <= 100) || math.Abs(p.CPUPercent*100-math.Round(p.CPUPercent*100)) > 1e-8 {
		return errors.New("Chrome CPU 上限请输入 0.01–100，最多两位小数")
	}
	if p.WorkingSetMaxMiB != 0 && (p.WorkingSetMaxMiB < chromeWorkingSetMinMiB || p.WorkingSetMaxMiB > chromeWorkingSetMaxMiB) {
		return fmt.Errorf("单进程物理内存上限请输入 0（不限）或 %d–%d MiB", chromeWorkingSetMinMiB, chromeWorkingSetMaxMiB)
	}
	switch p.GameModePreset {
	case chromePresetGaming, chromePresetSaver, "none":
	default:
		return errors.New("游戏模式联动预置仅支持 gaming、saver 或 none")
	}
	return nil
}

func (p chromePolicy) applyPatch(patch chromePolicyPatch) chromePolicy {
	out := p
	if len(p.DirPatterns) > 0 {
		out.DirPatterns = append([]string(nil), p.DirPatterns...)
	}
	if patch.Enabled != nil {
		out.Enabled = *patch.Enabled
	}
	if patch.MemoryPriority != nil {
		out.MemoryPriority = *patch.MemoryPriority
	}
	if patch.CPUPriority != nil {
		out.CPUPriority = strings.ToLower(strings.TrimSpace(*patch.CPUPriority))
	}
	if patch.EcoQoS != nil {
		out.EcoQoS = *patch.EcoQoS
	}
	if patch.WorkingSetMaxMiB != nil {
		out.WorkingSetMaxMiB = *patch.WorkingSetMaxMiB
	}
	if patch.HardWorkingSet != nil {
		out.HardWorkingSet = *patch.HardWorkingSet
	}
	if patch.CPUPercent != nil {
		out.CPUPercent = *patch.CPUPercent
	}
	if patch.DirPatterns != nil {
		out.DirPatterns = cleanChromeDirPatterns(*patch.DirPatterns)
	}
	if patch.GameModePreset != nil {
		out.GameModePreset = strings.ToLower(strings.TrimSpace(*patch.GameModePreset))
	}
	return out
}

type nestedJob struct {
	birth int64
	job   *job
	rate  float64
}

type managedChromeProc struct {
	birth             int64
	workingSetApplied bool
	origMinWS         uintptr
	origMaxWS         uintptr
	origWSFlags       uint32
	hasOrigWS         bool
}

type chromeController struct {
	mu         sync.Mutex
	sharedJob  *job
	sharedRate float64
	nested     map[uint32]nestedJob
	managed    map[uint32]managedChromeProc
}

func newChromeController() (*chromeController, error) {
	return newChromeControllerWithName(chromeSharedJobName)
}

func newChromeControllerWithName(jobName string) (*chromeController, error) {
	j, err := newJob(jobName)
	if err != nil {
		return nil, err
	}
	if err := j.cpu(0); err != nil {
		windows.CloseHandle(j.handle)
		return nil, err
	}
	return &chromeController{
		sharedJob: j,
		nested:    map[uint32]nestedJob{},
		managed:   map[uint32]managedChromeProc{},
	}, nil
}

func (c *chromeController) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	var errs []error
	if err := c.clearNestedJobsLocked(); err != nil {
		errs = append(errs, err)
	}
	if c.sharedJob != nil {
		if err := c.sharedJob.cpu(0); err != nil {
			errs = append(errs, err)
		}
		if err := windows.CloseHandle(c.sharedJob.handle); err != nil {
			errs = append(errs, err)
		}
		c.sharedJob = nil
		c.sharedRate = 0
	}
	c.managed = map[uint32]managedChromeProc{}
	return errors.Join(errs...)
}

func (c *chromeController) clearNestedJobsLocked() error {
	var errs []error
	for pid, nj := range c.nested {
		if nj.job != nil {
			if err := nj.job.cpu(0); err != nil {
				errs = append(errs, err)
			}
			if err := windows.CloseHandle(nj.job.handle); err != nil {
				errs = append(errs, err)
			}
		}
		delete(c.nested, pid)
	}
	return errors.Join(errs...)
}

func (c *chromeController) clearAllCPULimitsLocked() error {
	var errs []error
	if c.sharedJob != nil {
		if err := c.sharedJob.cpu(0); err != nil {
			errs = append(errs, err)
		}
		c.sharedRate = 0
	}
	if err := c.clearNestedJobsLocked(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func (c *chromeController) restoreAll() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.restoreAllLocked()
}

func (c *chromeController) restoreAllLocked() error {
	var errs []error
	if err := c.clearAllCPULimitsLocked(); err != nil {
		errs = append(errs, err)
	}
	for pid, mp := range c.managed {
		if err := restoreSingleChromeProcess(pid, mp); err != nil {
			errs = append(errs, err)
		}
		delete(c.managed, pid)
	}
	return errors.Join(errs...)
}

func (c *chromeController) reconcile(procs []process, pol chromePolicy) map[uint32]chromeProcessResult {
	results := make(map[uint32]chromeProcessResult, len(procs))
	if c == nil {
		for _, p := range procs {
			results[p.pid] = chromeProcessResult{State: "仅观察"}
		}
		return results
	}

	pol = pol.normalized()

	c.mu.Lock()
	defer c.mu.Unlock()

	if !pol.Enabled {
		_ = c.restoreAllLocked()
		for _, p := range procs {
			results[p.pid] = chromeProcessResult{State: "仅观察"}
		}
		return results
	}

	live := make(map[uint32]int64, len(procs))
	for _, p := range procs {
		live[p.pid] = p.birth
	}

	// Clean up exited processes or processes no longer matching DirPatterns.
	for pid, nj := range c.nested {
		if b, ok := live[pid]; !ok || b != nj.birth {
			if nj.job != nil {
				_ = nj.job.cpu(0)
				_ = windows.CloseHandle(nj.job.handle)
			}
			delete(c.nested, pid)
		}
	}
	for pid, mp := range c.managed {
		if b, ok := live[pid]; !ok || b != mp.birth {
			_ = restoreSingleChromeProcess(pid, mp)
			delete(c.managed, pid)
		}
	}

	// Reconcile CPU job limits before per-process assignment.
	wantCPU := pol.CPUPercent < 100
	if !wantCPU {
		_ = c.clearAllCPULimitsLocked()
	} else {
		if c.sharedJob != nil && c.sharedRate != pol.CPUPercent {
			if err := c.sharedJob.cpu(pol.CPUPercent); err == nil {
				c.sharedRate = pol.CPUPercent
			}
		}
		for pid, nj := range c.nested {
			if nj.job != nil && nj.rate != pol.CPUPercent {
				if err := nj.job.cpu(pol.CPUPercent); err == nil {
					nj.rate = pol.CPUPercent
					c.nested[pid] = nj
				}
			}
		}
	}

	wantClass := cpuPriorityClass(pol.CPUPriority)

	for _, p := range procs {
		if p.pid == 0 {
			continue
		}
		h, hasQuota, hasTerminate, err := openChromeProcessForPolicy(p.pid, p.birth, wantCPU)
		if err != nil {
			results[p.pid] = chromeProcessResult{
				Managed: false,
				State:   fmt.Sprintf("未纳入 · %v", err),
			}
			continue
		}

		mp := c.managed[p.pid]
		if mp.birth != p.birth {
			mp = managedChromeProc{birth: p.birth}
		}

		var firstErr error
		recordErr := func(e error) {
			if e != nil && firstErr == nil {
				firstErr = e
			}
		}

		// 1) Memory Priority (read first so Chrome resets are continuously countered).
		var memErr error
		if curMem, rerr := getProcessMemoryPriority(h); rerr != nil || curMem != pol.MemoryPriority {
			memErr = setProcessMemoryPriority(h, pol.MemoryPriority)
		}
		recordErr(memErr)

		// 2) CPU Priority Class.
		var prioErr error
		if curClass, rerr := windows.GetPriorityClass(h); rerr != nil || curClass != wantClass {
			prioErr = windows.SetPriorityClass(h, wantClass)
		}
		recordErr(prioErr)

		// 3) EcoQoS (ProcessPowerThrottling EXECUTION_SPEED).
		var ecoErr error
		if curEco, ok := getProcessEcoQoS(h); !ok || curEco != pol.EcoQoS {
			ecoErr = setProcessEcoQoS(h, pol.EcoQoS)
		}
		recordErr(ecoErr)

		// 4) Physical Working Set cap (never uses JOB_OBJECT_LIMIT_JOB_MEMORY).
		wsOK := false
		var wsErr error
		if pol.WorkingSetMaxMiB > 0 {
			if hasQuota {
				if !mp.hasOrigWS {
					if omin, omax, oflags, ok := getProcessWorkingSetSizeEx(h); ok {
						mp.origMinWS = omin
						mp.origMaxWS = omax
						mp.origWSFlags = oflags
						mp.hasOrigWS = true
					}
				}
				if err := applyProcessWorkingSetCap(h, pol.WorkingSetMaxMiB, pol.HardWorkingSet); err != nil {
					wsErr = err
				} else {
					mp.workingSetApplied = true
					wsOK = true
				}
			} else {
				wsErr = windows.ERROR_ACCESS_DENIED
			}
			recordErr(wsErr)
		} else if mp.workingSetApplied && hasQuota {
			if err := clearProcessWorkingSetLimit(h, mp); err == nil {
				mp.workingSetApplied = false
			}
		}

		// 5) Optional CPU percentage cap (shared Chrome job with transparent per-process nested job fallback).
		cpuLimited := false
		var cpuErr error
		if wantCPU {
			if hasQuota && hasTerminate {
				cpuLimited, cpuErr = c.ensureProcessCPUCapLocked(p, h, pol.CPUPercent)
			} else {
				cpuErr = windows.ERROR_ACCESS_DENIED
			}
			recordErr(cpuErr)
		}

		_ = windows.CloseHandle(h)

		managed := memErr == nil || prioErr == nil || (pol.EcoQoS && ecoErr == nil) || wsOK || cpuLimited
		if managed {
			c.managed[p.pid] = mp
			results[p.pid] = chromeProcessResult{
				Managed:    true,
				CPULimited: cpuLimited,
				State:      formatChromeState(pol, memErr == nil, prioErr == nil, ecoErr == nil, wsOK, cpuLimited, cpuErr != nil),
			}
		} else {
			results[p.pid] = chromeProcessResult{
				Managed: false,
				State:   fmt.Sprintf("未纳入 · %v", firstErr),
			}
		}
	}

	return results
}

func (c *chromeController) ensureProcessCPUCapLocked(p process, h windows.Handle, percent float64) (bool, error) {
	if nj, ok := c.nested[p.pid]; ok && nj.birth == p.birth && nj.job != nil {
		if nj.rate != percent {
			if err := nj.job.cpu(percent); err != nil {
				return false, err
			}
			nj.rate = percent
			c.nested[p.pid] = nj
		}
		return true, nil
	}

	if c.sharedJob != nil {
		inShared, err := c.sharedJob.contains(h)
		if err == nil && inShared {
			if c.sharedRate != percent {
				if err := c.sharedJob.cpu(percent); err != nil {
					return false, err
				}
				c.sharedRate = percent
			}
			return true, nil
		}

		assignErr := windows.AssignProcessToJobObject(c.sharedJob.handle, h)
		if assignErr == nil {
			if c.sharedRate != percent {
				if err := c.sharedJob.cpu(percent); err != nil {
					return false, err
				}
				c.sharedRate = percent
			}
			return true, nil
		}
		if !errors.Is(assignErr, windows.ERROR_ACCESS_DENIED) {
			return false, assignErr
		}
	}

	// Sandboxed child is already in an incompatible Chrome job: create a dedicated anonymous nested child job.
	nj, err := newJob("")
	if err != nil {
		return false, err
	}
	if err := windows.AssignProcessToJobObject(nj.handle, h); err != nil {
		_ = windows.CloseHandle(nj.handle)
		return false, err
	}
	if err := nj.cpu(percent); err != nil {
		_ = windows.CloseHandle(nj.handle)
		return false, err
	}
	if prev, ok := c.nested[p.pid]; ok && prev.job != nil {
		_ = prev.job.cpu(0)
		_ = windows.CloseHandle(prev.job.handle)
	}
	c.nested[p.pid] = nestedJob{birth: p.birth, job: nj, rate: percent}
	return true, nil
}

func (c *chromeController) trim(procs []process) chromeTrimResult {
	res := chromeTrimResult{Processes: len(procs)}
	if c == nil || len(procs) == 0 {
		return res
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	var beforeBytes, afterBytes uint64
	for _, p := range procs {
		h, err := openVerifiedProcess(p.pid, p.birth, windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_SET_QUOTA)
		if err != nil {
			res.Errors++
			beforeBytes += p.workingSet
			afterBytes += p.workingSet
			continue
		}
		beforeWS, ok := getProcessWorkingSetBytes(h)
		if !ok {
			beforeWS = p.workingSet
		}
		beforeBytes += beforeWS

		if err := windows.SetProcessWorkingSetSizeEx(h, ^uintptr(0), ^uintptr(0), 0); err != nil {
			res.Errors++
			afterBytes += beforeWS
		} else {
			res.Trimmed++
			if afterWS, ok := getProcessWorkingSetBytes(h); ok {
				afterBytes += afterWS
			} else {
				afterBytes += beforeWS
			}
		}
		_ = windows.CloseHandle(h)
	}

	res.BeforeGiB = float64(beforeBytes) / (1 << 30)
	res.AfterGiB = float64(afterBytes) / (1 << 30)
	return res
}

func formatChromeState(pol chromePolicy, memOK, prioOK, ecoOK, wsOK, cpuLimited, cpuFailed bool) string {
	var parts []string

	base := ""
	if memOK {
		switch pol.MemoryPriority {
		case memoryPriorityVeryLow:
			base = "极低"
		case memoryPriorityLow:
			base = "低优"
		case memoryPriorityMedium:
			base = "中优"
		case memoryPriorityBelowNormal:
			base = "次低"
		default:
			if prioOK {
				switch pol.CPUPriority {
				case "idle":
					base = "空闲"
				case "below_normal":
					base = "低优"
				default:
					base = "正常"
				}
			} else {
				base = "正常"
			}
		}
	} else if prioOK {
		switch pol.CPUPriority {
		case "idle":
			base = "空闲"
		case "below_normal":
			base = "低优"
		default:
			base = "正常"
		}
	}
	if base != "" {
		parts = append(parts, base)
	}
	if prioOK && pol.CPUPriority == "idle" && base != "空闲" {
		parts = append(parts, "空闲CPU")
	}
	if pol.EcoQoS && ecoOK {
		parts = append(parts, "EcoQoS")
	}
	if pol.WorkingSetMaxMiB > 0 && wsOK {
		if pol.HardWorkingSet {
			parts = append(parts, fmt.Sprintf("物理≤%dMiB", pol.WorkingSetMaxMiB))
		} else {
			parts = append(parts, fmt.Sprintf("软物理≤%dMiB", pol.WorkingSetMaxMiB))
		}
	}
	if pol.CPUPercent < 100 {
		if cpuLimited {
			parts = append(parts, fmt.Sprintf("CPU≤%g%%", pol.CPUPercent))
		} else if cpuFailed {
			parts = append(parts, "CPU未限")
		}
	}
	if len(parts) == 0 {
		return "已治理"
	}
	return strings.Join(parts, " · ")
}

func cpuPriorityClass(priority string) uint32 {
	switch strings.ToLower(strings.TrimSpace(priority)) {
	case "idle":
		return windows.IDLE_PRIORITY_CLASS
	case "normal":
		return windows.NORMAL_PRIORITY_CLASS
	default:
		return windows.BELOW_NORMAL_PRIORITY_CLASS
	}
}

func openVerifiedProcess(pid uint32, birth int64, access uint32) (windows.Handle, error) {
	h, err := windows.OpenProcess(access, false, pid)
	if err != nil {
		return 0, err
	}
	var b, end, k, u windows.Filetime
	if err = windows.GetProcessTimes(h, &b, &end, &k, &u); err != nil {
		_ = windows.CloseHandle(h)
		return 0, err
	}
	if int64(b.HighDateTime)<<32|int64(b.LowDateTime) != birth {
		_ = windows.CloseHandle(h)
		return 0, errProcessReplaced
	}
	return h, nil
}

func openChromeProcessForPolicy(pid uint32, birth int64, needTerminate bool) (windows.Handle, bool, bool, error) {
	access := uint32(windows.PROCESS_QUERY_LIMITED_INFORMATION | windows.PROCESS_SET_INFORMATION | windows.PROCESS_SET_QUOTA)
	if needTerminate {
		access |= windows.PROCESS_TERMINATE
	}
	h, err := openVerifiedProcess(pid, birth, access)
	if err == nil {
		return h, true, needTerminate, nil
	}
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return 0, false, false, err
	}
	if needTerminate {
		accessNoTerm := uint32(windows.PROCESS_QUERY_LIMITED_INFORMATION | windows.PROCESS_SET_INFORMATION | windows.PROCESS_SET_QUOTA)
		if h2, err2 := openVerifiedProcess(pid, birth, accessNoTerm); err2 == nil {
			return h2, true, false, nil
		}
	}
	accessMin := uint32(windows.PROCESS_QUERY_LIMITED_INFORMATION | windows.PROCESS_SET_INFORMATION)
	h3, err3 := openVerifiedProcess(pid, birth, accessMin)
	if err3 != nil {
		return 0, false, false, err3
	}
	return h3, false, false, nil
}

func restoreSingleChromeProcess(pid uint32, mp managedChromeProc) error {
	h, hasQuota, _, err := openChromeProcessForPolicy(pid, mp.birth, false)
	if err != nil {
		// Process already exited or PID reused: nothing to restore.
		if errors.Is(err, errProcessReplaced) || errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return nil
		}
		return err
	}
	defer windows.CloseHandle(h)

	var errs []error
	if curMem, rerr := getProcessMemoryPriority(h); rerr != nil || curMem != memoryPriorityNormal {
		if err := setProcessMemoryPriority(h, memoryPriorityNormal); err != nil {
			errs = append(errs, err)
		}
	}
	if curClass, rerr := windows.GetPriorityClass(h); rerr != nil || curClass != windows.NORMAL_PRIORITY_CLASS {
		if err := windows.SetPriorityClass(h, windows.NORMAL_PRIORITY_CLASS); err != nil {
			errs = append(errs, err)
		}
	}
	if err := setProcessEcoQoS(h, false); err != nil {
		errs = append(errs, err)
	}
	if mp.workingSetApplied && hasQuota {
		if err := clearProcessWorkingSetLimit(h, mp); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func getProcessMemoryPriority(h windows.Handle) (uint32, error) {
	var info memoryPriorityInfo
	r1, _, err := procGetProcessInformation.Call(
		uintptr(h),
		uintptr(processMemoryPriorityClass),
		uintptr(unsafe.Pointer(&info)),
		uintptr(unsafe.Sizeof(info)),
	)
	if r1 == 0 {
		if err == windows.ERROR_SUCCESS {
			err = errors.New("GetProcessInformation(ProcessMemoryPriority) failed")
		}
		return 0, err
	}
	return info.MemoryPriority, nil
}

func setProcessMemoryPriority(h windows.Handle, priority uint32) error {
	info := memoryPriorityInfo{MemoryPriority: priority}
	r1, _, err := procSetProcessInformation.Call(
		uintptr(h),
		uintptr(processMemoryPriorityClass),
		uintptr(unsafe.Pointer(&info)),
		uintptr(unsafe.Sizeof(info)),
	)
	if r1 == 0 {
		if err == windows.ERROR_SUCCESS {
			err = errors.New("SetProcessInformation(ProcessMemoryPriority) failed")
		}
		return err
	}
	return nil
}

func getProcessEcoQoS(h windows.Handle) (bool, bool) {
	var info processPowerThrottlingState
	info.Version = processPowerThrottlingCurrentVersion
	r1, _, _ := procGetProcessInformation.Call(
		uintptr(h),
		uintptr(processPowerThrottlingClass),
		uintptr(unsafe.Pointer(&info)),
		uintptr(unsafe.Sizeof(info)),
	)
	if r1 != 0 {
		enabled := (info.ControlMask&processPowerThrottlingExecutionSpeed) != 0 &&
			(info.StateMask&processPowerThrottlingExecutionSpeed) != 0
		return enabled, true
	}
	var retLen uint32
	if err := windows.NtQueryInformationProcess(h, windows.ProcessActivityThrottleState, unsafe.Pointer(&info), uint32(unsafe.Sizeof(info)), &retLen); err == nil {
		enabled := (info.ControlMask&processPowerThrottlingExecutionSpeed) != 0 &&
			(info.StateMask&processPowerThrottlingExecutionSpeed) != 0
		return enabled, true
	}
	return false, false
}

func setProcessEcoQoS(h windows.Handle, enable bool) error {
	info := processPowerThrottlingState{
		Version: processPowerThrottlingCurrentVersion,
	}
	if enable {
		info.ControlMask = processPowerThrottlingExecutionSpeed
		info.StateMask = processPowerThrottlingExecutionSpeed
	}
	r1, _, err := procSetProcessInformation.Call(
		uintptr(h),
		uintptr(processPowerThrottlingClass),
		uintptr(unsafe.Pointer(&info)),
		uintptr(unsafe.Sizeof(info)),
	)
	if r1 == 0 {
		if err == windows.ERROR_SUCCESS {
			err = errors.New("SetProcessInformation(ProcessPowerThrottling) failed")
		}
		return err
	}
	return nil
}

func getProcessWorkingSetSizeEx(h windows.Handle) (minWS, maxWS uintptr, flags uint32, ok bool) {
	r1, _, _ := procGetProcessWorkingSetSizeEx.Call(
		uintptr(h),
		uintptr(unsafe.Pointer(&minWS)),
		uintptr(unsafe.Pointer(&maxWS)),
		uintptr(unsafe.Pointer(&flags)),
	)
	return minWS, maxWS, flags, r1 != 0
}

func applyProcessWorkingSetCap(h windows.Handle, maxMiB uint64, hard bool) error {
	maxWS := uintptr(maxMiB) << 20
	minWS := uintptr(4 << 20)
	if quarter := maxWS / 4; quarter < minWS {
		minWS = quarter
	}
	minWS &^= 4095
	if minWS < 204800 {
		minWS = 204800
	}
	flags := uint32(windows.QUOTA_LIMITS_HARDWS_MIN_DISABLE | windows.QUOTA_LIMITS_HARDWS_MAX_DISABLE)
	if hard {
		flags = windows.QUOTA_LIMITS_HARDWS_MIN_DISABLE | windows.QUOTA_LIMITS_HARDWS_MAX_ENABLE
	}
	if _, curMax, curFlags, ok := getProcessWorkingSetSizeEx(h); ok {
		curHardMax := (curFlags & windows.QUOTA_LIMITS_HARDWS_MAX_ENABLE) != 0
		curHardMin := (curFlags & windows.QUOTA_LIMITS_HARDWS_MIN_ENABLE) != 0
		if curMax == maxWS && curHardMax == hard && !curHardMin {
			return nil
		}
	}
	return windows.SetProcessWorkingSetSizeEx(h, minWS, maxWS, flags)
}

func clearProcessWorkingSetLimit(h windows.Handle, mp managedChromeProc) error {
	flags := uint32(windows.QUOTA_LIMITS_HARDWS_MIN_DISABLE | windows.QUOTA_LIMITS_HARDWS_MAX_DISABLE)
	if mp.hasOrigWS && mp.origMinWS > 0 && mp.origMaxWS > mp.origMinWS {
		if err := windows.SetProcessWorkingSetSizeEx(h, mp.origMinWS, mp.origMaxWS, flags); err == nil {
			return nil
		}
	}
	return windows.SetProcessWorkingSetSizeEx(h, 1<<20, 64<<20, flags)
}

func getProcessWorkingSetBytes(h windows.Handle) (uint64, bool) {
	var mc processMemoryCounters
	mc.CB = uint32(unsafe.Sizeof(mc))
	r1, _, _ := procK32GetProcessMemoryInfo.Call(
		uintptr(h),
		uintptr(unsafe.Pointer(&mc)),
		uintptr(mc.CB),
	)
	if r1 == 0 {
		return 0, false
	}
	return uint64(mc.WorkingSetSize), true
}
