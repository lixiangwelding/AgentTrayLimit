package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TestChromePolicyProbe acts as a safe disposable child process for kernel policy tests.
// It never touches any real browser process.
func TestChromePolicyProbe(t *testing.T) {
	if os.Getenv("AGENTTRAY_CHROME_PROBE") != "1" {
		return
	}
	var held [][]byte
	fmt.Println("ready")
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case strings.HasPrefix(line, "touch:"):
			var mb int
			fmt.Sscanf(line, "touch:%d", &mb)
			if mb <= 0 {
				mb = 16
			}
			buf := make([]byte, mb<<20)
			for i := 0; i < len(buf); i += 4096 {
				buf[i] = byte(i/4096 + 1)
			}
			held = append(held, buf)
			fmt.Printf("touched:%d\n", len(held))
		case line == "ping":
			fmt.Println("pong")
		case line == "exit":
			return
		}
	}
}

type chromeProbe struct {
	p      process
	cmd    *exec.Cmd
	input  io.WriteCloser
	output *bufio.Scanner
	cancel context.CancelFunc
	closed bool
}

func startChromeProbe(t *testing.T, extraArgs ...string) *chromeProbe {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	args := []string{"-test.run=^TestChromePolicyProbe$"}
	if len(extraArgs) > 0 {
		args = append(args, "--")
		args = append(args, extraArgs...)
	}
	cmd := exec.CommandContext(ctx, os.Args[0], args...)
	cmd.Env = append(os.Environ(), "AGENTTRAY_CHROME_PROBE=1")
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	cp := &chromeProbe{
		cmd:    cmd,
		input:  in,
		output: bufio.NewScanner(out),
		cancel: cancel,
	}
	t.Cleanup(func() { cp.stop() })
	if !cp.output.Scan() || cp.output.Text() != "ready" {
		cp.stop()
		t.Fatal("chrome probe helper failed to start")
	}
	all, err := snapshot()
	if err != nil {
		t.Fatal(err)
	}
	p, ok := all[uint32(cmd.Process.Pid)]
	if !ok {
		t.Fatalf("probe pid %d missing from snapshot", cmd.Process.Pid)
	}
	cp.p = p
	return cp
}

func (cp *chromeProbe) send(t *testing.T, msg string) string {
	t.Helper()
	if _, err := fmt.Fprintln(cp.input, msg); err != nil {
		t.Fatalf("probe send %q: %v", msg, err)
	}
	if !cp.output.Scan() {
		t.Fatalf("probe no reply for %q (err=%v)", msg, cp.output.Err())
	}
	return cp.output.Text()
}

func (cp *chromeProbe) stop() {
	if cp.closed {
		return
	}
	cp.closed = true
	_, _ = fmt.Fprintln(cp.input, "exit")
	_ = cp.input.Close()
	_ = cp.cmd.Wait()
	cp.cancel()
}

func TestChromeCommandLineMatchingAndInheritance(t *testing.T) {
	if candidate("chrome.exe") || candidate("Chrome.exe") {
		t.Fatal("chrome.exe must not be a generic candidate (normal Chrome must never appear in Unknown)")
	}

	patterns := defaultChromeDirPatterns()
	cases := []struct {
		name         string
		cmdLine      string
		wantApp      string
		wantEvidence string
	}{
		{
			name:         "gflow-cli unquoted user-data-dir",
			cmdLine:      `"C:\Program Files\Google\Chrome\Application\chrome.exe" --remote-debugging-port=9222 --user-data-dir=C:\Users\99321\AppData\Local\gflow-cli\profile_ultra2_flow`,
			wantApp:      appPipelineChrome,
			wantEvidence: "流水线浏览器 · profile_ultra2_flow",
		},
		{
			name:         "gflow-cli quoted value with spaces",
			cmdLine:      `"C:\Program Files\Google\Chrome\Application\chrome.exe" --user-data-dir="C:\Users\99321\AppData\Local\GFLOW-CLI\my flow profile"`,
			wantApp:      appPipelineChrome,
			wantEvidence: "流水线浏览器 · my flow profile",
		},
		{
			name:         "whole flag quoted Chinese pattern",
			cmdLine:      `"C:\Program Files\Google\Chrome\Application\chrome.exe" "--user-data-dir=D:\AI视频流水线\acc_01\" --headless=new`,
			wantApp:      appPipelineChrome,
			wantEvidence: "流水线浏览器 · acc_01",
		},
		{
			name:         "space separated user-data-dir flowbrowser",
			cmdLine:      `"C:\Program Files\Google\Chrome\Application\chrome.exe" --user-data-dir "D:\tools\FlowBrowser\slot3" --remote-debugging-port=9333`,
			wantApp:      appPipelineChrome,
			wantEvidence: "流水线浏览器 · slot3",
		},
		{
			name:         "crashpad handler fallback database path",
			cmdLine:      `"C:\Program Files\Google\Chrome\Application\chrome.exe" --type=crashpad-handler --database=C:\Users\99321\AppData\Local\gflow-cli\profile_default\Crashpad`,
			wantApp:      appPipelineChrome,
			wantEvidence: "流水线浏览器 · gflow-cli",
		},
		{
			name:    "normal Chrome without arguments",
			cmdLine: `"C:\Program Files\Google\Chrome\Application\chrome.exe"`,
			wantApp: "",
		},
		{
			name:    "normal Chrome with default profile directory",
			cmdLine: `"C:\Program Files\Google\Chrome\Application\chrome.exe" --profile-directory=Default`,
			wantApp: "",
		},
		{
			name:    "normal Chrome with standard User Data",
			cmdLine: `"C:\Program Files\Google\Chrome\Application\chrome.exe" --user-data-dir="C:\Users\99321\AppData\Local\Google\Chrome\User Data"`,
			wantApp: "",
		},
		{
			name:    "normal Chrome visiting URL containing pattern",
			cmdLine: `"C:\Program Files\Google\Chrome\Application\chrome.exe" https://example.com/docs/gflow-cli`,
			wantApp: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := chromeIdentityFromCommandLine(tc.cmdLine, patterns)
			if got.App != tc.wantApp {
				t.Fatalf("App = %q, want %q (evidence=%q)", got.App, tc.wantApp, got.Evidence)
			}
			if tc.wantEvidence != "" && got.Evidence != tc.wantEvidence {
				t.Fatalf("Evidence = %q, want %q", got.Evidence, tc.wantEvidence)
			}
		})
	}

	// Verify targets() ancestor inheritance and isolation from normal Chrome and parent Agent.
	all := map[uint32]process{
		10: {pid: 10, parent: 1, birth: 10, name: "codex.exe", identity: identity{"Codex", "fixture"}},
		20: {pid: 20, parent: 10, birth: 20, name: "chrome.exe", identity: identity{appPipelineChrome, "流水线浏览器 · profile_default"}},
		21: {pid: 21, parent: 20, birth: 21, name: "chrome.exe"}, // renderer
		22: {pid: 22, parent: 20, birth: 22, name: "chrome.exe"}, // gpu-process
		23: {pid: 23, parent: 20, birth: 23, name: "chrome.exe"}, // utility
		30: {pid: 30, parent: 1, birth: 30, name: "chrome.exe"},  // normal Chrome browser
		31: {pid: 31, parent: 30, birth: 31, name: "chrome.exe"}, // normal Chrome renderer
	}
	got := map[uint32]identity{}
	for _, p := range targets(all, 9999) {
		got[p.pid] = p.identity
	}
	if got[10].App != "Codex" {
		t.Fatalf("expected pid 10 Codex, got %+v", got[10])
	}
	for _, pid := range []uint32{20, 21, 22, 23} {
		if got[pid].App != appPipelineChrome {
			t.Fatalf("pid %d expected %s, got %+v", pid, appPipelineChrome, got[pid])
		}
	}
	if _, ok := got[30]; ok {
		t.Fatalf("normal Chrome browser pid 30 must not be selected: %+v", got[30])
	}
	if _, ok := got[31]; ok {
		t.Fatalf("normal Chrome child pid 31 must not be selected: %+v", got[31])
	}
}

func TestNtQueryCommandLineAndMetaCachePruning(t *testing.T) {
	probe := startChromeProbe(t, "--user-data-dir=C:\\Users\\test\\AppData\\Local\\gflow-cli\\profile_unit", "--remote-debugging-port=19222")
	if probe.p.workingSet == 0 {
		t.Fatal("expected snapshot() to populate workingSet > 0")
	}

	meta, ok := queryChromeMeta(probe.p)
	if !ok {
		t.Fatal("queryChromeMeta failed on live probe subprocess")
	}
	if !strings.Contains(meta.cmdLine, "gflow-cli") {
		t.Fatalf("expected NtQueryInformationProcess command line to contain gflow-cli, got %q", meta.cmdLine)
	}
	id := chromeIdentityFromCommandLine(meta.cmdLine, defaultChromeDirPatterns())
	if id.App != appPipelineChrome || id.Evidence != "流水线浏览器 · profile_unit" {
		t.Fatalf("unexpected identity from live command line: %+v", id)
	}

	// Verify entry is cached and then pruned after exit.
	key := processKey{pid: probe.p.pid, birth: probe.p.birth}
	chromeMetaMu.Lock()
	_, cached := chromeMetaCache[key]
	chromeMetaMu.Unlock()
	if !cached {
		t.Fatal("expected probe metadata to be cached")
	}

	probe.stop()
	pruneChromeMetaCache(map[uint32]process{})
	chromeMetaMu.Lock()
	_, stillCached := chromeMetaCache[key]
	chromeMetaMu.Unlock()
	if stillCached {
		t.Fatal("expected exited process metadata to be pruned from chromeMetaCache")
	}
}

func TestChromePolicyDefaultsNormalizeValidatePatch(t *testing.T) {
	defPatterns := defaultChromeDirPatterns()
	if len(defPatterns) != 3 || defPatterns[0] != "gflow-cli" || defPatterns[1] != "flowbrowser" || defPatterns[2] != "ai视频流水线" {
		t.Fatalf("unexpected default patterns: %v", defPatterns)
	}
	defPatterns[0] = "mutated"
	if defaultChromeDirPatterns()[0] != "gflow-cli" {
		t.Fatal("defaultChromeDirPatterns must return a fresh slice copy")
	}

	def := defaultChromePolicy()
	if !def.Enabled || def.MemoryPriority != 2 || def.CPUPriority != "below_normal" || !def.EcoQoS || def.WorkingSetMaxMiB != 0 || !def.HardWorkingSet || def.CPUPercent != 100 || def.GameModePreset != chromePresetGaming {
		t.Fatalf("unexpected defaultChromePolicy: %+v", def)
	}
	if err := def.validate(); err != nil {
		t.Fatalf("defaultChromePolicy should be valid: %v", err)
	}

	// Zero-value normalization (also covers upgrading v0.3.0 config without gameModePreset).
	norm := (chromePolicy{
		DirPatterns:    []string{"  ", "GFlow-CLI ", "gflow-cli", "FlowBrowser"},
		GameModePreset: "  SAVER ",
	}).normalized()
	if norm.Enabled {
		t.Fatal("normalized() must preserve Enabled=false")
	}
	if norm.MemoryPriority != 2 || norm.CPUPriority != "below_normal" || norm.CPUPercent != 100 || norm.GameModePreset != chromePresetSaver {
		t.Fatalf("normalized() defaults wrong: %+v", norm)
	}
	if len(norm.DirPatterns) != 2 || norm.DirPatterns[0] != "GFlow-CLI" || norm.DirPatterns[1] != "FlowBrowser" {
		t.Fatalf("normalized() pattern dedupe/trim wrong: %v", norm.DirPatterns)
	}
	if err := norm.validate(); err != nil {
		t.Fatalf("normalized policy should validate: %v", err)
	}

	emptyNorm := (chromePolicy{}).normalized()
	if len(emptyNorm.DirPatterns) != 3 || emptyNorm.GameModePreset != chromePresetGaming {
		t.Fatalf("empty fields should fall back to defaults: %+v", emptyNorm)
	}

	// Validation boundary checks.
	invalid := []chromePolicy{
		{MemoryPriority: 0, CPUPriority: "below_normal", CPUPercent: 100, GameModePreset: "gaming"},
		{MemoryPriority: 6, CPUPriority: "below_normal", CPUPercent: 100, GameModePreset: "gaming"},
		{MemoryPriority: 2, CPUPriority: "", CPUPercent: 100, GameModePreset: "gaming"},
		{MemoryPriority: 2, CPUPriority: "high", CPUPercent: 100, GameModePreset: "gaming"},
		{MemoryPriority: 2, CPUPriority: "normal", CPUPercent: 0, GameModePreset: "gaming"},
		{MemoryPriority: 2, CPUPriority: "normal", CPUPercent: -5, GameModePreset: "gaming"},
		{MemoryPriority: 2, CPUPriority: "normal", CPUPercent: 100.01, GameModePreset: "gaming"},
		{MemoryPriority: 2, CPUPriority: "normal", CPUPercent: 12.345, GameModePreset: "gaming"},
		{MemoryPriority: 2, CPUPriority: "normal", CPUPercent: math.NaN(), GameModePreset: "gaming"},
		{MemoryPriority: 2, CPUPriority: "normal", CPUPercent: math.Inf(1), GameModePreset: "gaming"},
		{MemoryPriority: 2, CPUPriority: "normal", CPUPercent: 100, WorkingSetMaxMiB: 1, GameModePreset: "gaming"},
		{MemoryPriority: 2, CPUPriority: "normal", CPUPercent: 100, WorkingSetMaxMiB: 16, GameModePreset: "gaming"},
		{MemoryPriority: 2, CPUPriority: "normal", CPUPercent: 100, WorkingSetMaxMiB: 300000, GameModePreset: "gaming"},
		{MemoryPriority: 2, CPUPriority: "normal", CPUPercent: 100, GameModePreset: ""},
		{MemoryPriority: 2, CPUPriority: "normal", CPUPercent: 100, GameModePreset: "balanced"},
		{MemoryPriority: 2, CPUPriority: "normal", CPUPercent: 100, GameModePreset: "off"},
		{MemoryPriority: 2, CPUPriority: "normal", CPUPercent: 100, GameModePreset: "invalid"},
	}
	for i, p := range invalid {
		if err := p.validate(); err == nil {
			t.Fatalf("case %d accepted invalid policy %+v", i, p)
		}
	}

	valid := []chromePolicy{
		{MemoryPriority: 1, CPUPriority: "idle", CPUPercent: 0.01, WorkingSetMaxMiB: 32, GameModePreset: "gaming"},
		{MemoryPriority: 5, CPUPriority: "normal", CPUPercent: 12.53, WorkingSetMaxMiB: 262144, GameModePreset: "saver"},
		{MemoryPriority: 3, CPUPriority: "below_normal", CPUPercent: 100, WorkingSetMaxMiB: 0, GameModePreset: "none"},
	}
	for i, p := range valid {
		if err := p.validate(); err != nil {
			t.Fatalf("case %d rejected valid policy %+v: %v", i, p, err)
		}
	}

	// Patch & JSON tags verification.
	mem1 := uint32(1)
	idle := "IDLE"
	ecoOff := false
	ws := uint64(512)
	cpu25 := 25.5
	pats := []string{" custom-dir ", "CUSTOM-DIR"}
	gmMode := " NONE "
	patched := def.applyPatch(chromePolicyPatch{
		MemoryPriority:   &mem1,
		CPUPriority:      &idle,
		EcoQoS:           &ecoOff,
		WorkingSetMaxMiB: &ws,
		CPUPercent:       &cpu25,
		DirPatterns:      &pats,
		GameModePreset:   &gmMode,
	})
	if err := patched.validate(); err != nil {
		t.Fatalf("patched policy invalid: %v", err)
	}
	if !patched.Enabled || patched.MemoryPriority != 1 || patched.CPUPriority != "idle" || patched.EcoQoS || patched.WorkingSetMaxMiB != 512 || patched.CPUPercent != 25.5 || len(patched.DirPatterns) != 1 || patched.DirPatterns[0] != "custom-dir" || patched.GameModePreset != "none" {
		t.Fatalf("unexpected patched policy: %+v", patched)
	}
	if def.DirPatterns[0] != "gflow-cli" {
		t.Fatal("applyPatch mutated original policy DirPatterns")
	}

	raw, err := json.Marshal(patched)
	if err != nil {
		t.Fatal(err)
	}
	var asMap map[string]any
	if err := json.Unmarshal(raw, &asMap); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"enabled", "memoryPriority", "cpuPriority", "ecoQoS", "workingSetMaxMiB", "hardWorkingSet", "cpuPercent", "dirPatterns", "gameModePreset"} {
		if _, ok := asMap[key]; !ok {
			t.Fatalf("missing JSON key %q in %s", key, string(raw))
		}
	}
}

func TestChromePresetsAndGameModeLinkage(t *testing.T) {
	presets := chromePresets()
	if len(presets) != 4 {
		t.Fatalf("expected 4 presets, got %d", len(presets))
	}
	wantIDs := []string{chromePresetBalanced, chromePresetSaver, chromePresetGaming, chromePresetOff}
	for i, wantID := range wantIDs {
		if presets[i].ID != wantID {
			t.Fatalf("preset[%d].ID = %q, want %q", i, presets[i].ID, wantID)
		}
	}
	if presets[0].AutoTrim || !presets[1].AutoTrim || !presets[2].AutoTrim || presets[3].AutoTrim {
		t.Fatalf("unexpected AutoTrim flags: %+v", presets)
	}
	if presets[1].WorkingSetMaxMiB != 384 || !presets[1].HardWorkingSet || presets[1].MemoryPriority != 1 || presets[1].CPUPriority != "below_normal" || presets[1].CPUPercent != 100 {
		t.Fatalf("unexpected saver preset: %+v", presets[1])
	}
	if presets[2].WorkingSetMaxMiB != 256 || !presets[2].HardWorkingSet || presets[2].MemoryPriority != 1 || presets[2].CPUPriority != "idle" || presets[2].CPUPercent != 15 {
		t.Fatalf("unexpected gaming preset: %+v", presets[2])
	}
	if presets[3].Enabled || presets[3].MemoryPriority != 5 || presets[3].CPUPriority != "normal" || presets[3].EcoQoS {
		t.Fatalf("unexpected off preset: %+v", presets[3])
	}

	// Verify chromePresetSpec JSON tags.
	specRaw, err := json.Marshal(presets[2])
	if err != nil {
		t.Fatal(err)
	}
	var specMap map[string]any
	if err := json.Unmarshal(specRaw, &specMap); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"id", "name", "summary", "autoTrim", "enabled", "memoryPriority", "cpuPriority", "ecoQoS", "workingSetMaxMiB", "hardWorkingSet", "cpuPercent"} {
		if _, ok := specMap[key]; !ok {
			t.Fatalf("missing chromePresetSpec JSON key %q in %s", key, string(specRaw))
		}
	}

	// Round-trip generate + validate + match for all 4 presets while preserving DirPatterns & GameModePreset.
	base := chromePolicy{
		Enabled:        true,
		DirPatterns:    []string{"my-pipe", "gflow-cli"},
		GameModePreset: chromePresetSaver,
	}
	for _, id := range []string{" balanced ", "SAVER", "Gaming", "off"} {
		pol, spec, err := chromePresetPolicy(id, base)
		if err != nil {
			t.Fatalf("chromePresetPolicy(%q): %v", id, err)
		}
		if err := pol.validate(); err != nil {
			t.Fatalf("preset %q policy failed validate: %v", id, err)
		}
		if len(pol.DirPatterns) != 2 || pol.DirPatterns[0] != "my-pipe" || pol.GameModePreset != chromePresetSaver {
			t.Fatalf("preset %q did not preserve base DirPatterns/GameModePreset: %+v", id, pol)
		}
		if got := matchChromePreset(pol); got != spec.ID {
			t.Fatalf("matchChromePreset(%q) = %q, want %q", id, got, spec.ID)
		}
	}
	if _, _, err := chromePresetPolicy("turbo", base); err == nil {
		t.Fatal("expected error for unknown preset id")
	}

	// matchChromePreset edge cases.
	balSoftWS := defaultChromePolicy()
	balSoftWS.HardWorkingSet = false // WorkingSetMaxMiB==0, so HardWorkingSet should not break balanced match.
	if got := matchChromePreset(balSoftWS); got != chromePresetBalanced {
		t.Fatalf("balanced with HardWorkingSet=false matched %q, want %q", got, chromePresetBalanced)
	}
	saverSoftWS, _, _ := chromePresetPolicy(chromePresetSaver, base)
	saverSoftWS.HardWorkingSet = false // WorkingSetMaxMiB>0, so soft WS must be custom.
	if got := matchChromePreset(saverSoftWS); got != chromePresetCustom {
		t.Fatalf("saver with HardWorkingSet=false matched %q, want %q", got, chromePresetCustom)
	}
	disabledSaver, _, _ := chromePresetPolicy(chromePresetSaver, base)
	disabledSaver.Enabled = false
	if got := matchChromePreset(disabledSaver); got != chromePresetOff {
		t.Fatalf("disabled policy matched %q, want %q", got, chromePresetOff)
	}
	customPol := defaultChromePolicy()
	customPol.CPUPercent = 20
	if got := matchChromePreset(customPol); got != chromePresetCustom {
		t.Fatalf("custom CPU policy matched %q, want %q", got, chromePresetCustom)
	}

	// Smooth v0.3.0 config upgrade (JSON without gameModePreset).
	var legacy chromePolicy
	if err := json.Unmarshal([]byte(`{"enabled":true,"memoryPriority":2,"cpuPriority":"below_normal","ecoQoS":true,"workingSetMaxMiB":0,"hardWorkingSet":true,"cpuPercent":100}`), &legacy); err != nil {
		t.Fatal(err)
	}
	upgraded := legacy.normalized()
	if upgraded.GameModePreset != chromePresetGaming || upgraded.validate() != nil || matchChromePreset(upgraded) != chromePresetBalanced {
		t.Fatalf("legacy v0.3.0 upgrade unexpected: %+v", upgraded)
	}

	// effectiveChromePolicy game mode linkage and restore.
	savedBalanced := defaultChromePolicy()
	savedBalanced.DirPatterns = []string{"custom-gflow"}
	if eff, overridden := effectiveChromePolicy(savedBalanced, false); overridden || matchChromePreset(eff) != chromePresetBalanced {
		t.Fatalf("gaming=false should keep saved balanced: eff=%+v overridden=%v", eff, overridden)
	}
	effGaming, overridden := effectiveChromePolicy(savedBalanced, true)
	if !overridden || matchChromePreset(effGaming) != chromePresetGaming || effGaming.CPUPercent != 15 || effGaming.WorkingSetMaxMiB != 256 || len(effGaming.DirPatterns) != 1 || effGaming.DirPatterns[0] != "custom-gflow" {
		t.Fatalf("gaming=true should override to gaming preset: eff=%+v overridden=%v", effGaming, overridden)
	}

	// Saver linkage.
	savedSaverLink := savedBalanced
	savedSaverLink.GameModePreset = chromePresetSaver
	effSaver, overridden := effectiveChromePolicy(savedSaverLink, true)
	if !overridden || matchChromePreset(effSaver) != chromePresetSaver || effSaver.WorkingSetMaxMiB != 384 {
		t.Fatalf("gaming=true with saver linkage unexpected: eff=%+v overridden=%v", effSaver, overridden)
	}

	// Disabled everyday mode ("off") still engages gaming linkage when gaming=true, then returns to "off" when gaming=false.
	savedOff, _, _ := chromePresetPolicy(chromePresetOff, defaultChromePolicy())
	if eff, overridden := effectiveChromePolicy(savedOff, true); !overridden || !eff.Enabled || matchChromePreset(eff) != chromePresetGaming {
		t.Fatalf("saved off + gaming=true should engage gaming preset: eff=%+v overridden=%v", eff, overridden)
	}
	if eff, overridden := effectiveChromePolicy(savedOff, false); overridden || eff.Enabled || matchChromePreset(eff) != chromePresetOff {
		t.Fatalf("saved off + gaming=false should restore off: eff=%+v overridden=%v", eff, overridden)
	}

	// Linkage disabled ("none") or empty GameModePreset does not override.
	savedNone := savedBalanced
	savedNone.GameModePreset = "none"
	if eff, overridden := effectiveChromePolicy(savedNone, true); overridden || matchChromePreset(eff) != chromePresetBalanced {
		t.Fatalf("GameModePreset=none must not override: eff=%+v overridden=%v", eff, overridden)
	}
	savedEmpty := savedBalanced
	savedEmpty.GameModePreset = ""
	if eff, overridden := effectiveChromePolicy(savedEmpty, true); overridden || matchChromePreset(eff) != chromePresetBalanced {
		t.Fatalf("empty GameModePreset must not override: eff=%+v overridden=%v", eff, overridden)
	}
}

func TestChromePolicyKernelControlsTrimAndRestore(t *testing.T) {
	probe := startChromeProbe(t)
	cc, err := newChromeControllerWithName("")
	if err != nil {
		t.Fatal(err)
	}
	defer cc.Close()

	h, err := openVerifiedProcess(probe.p.pid, probe.p.birth, windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_SET_INFORMATION|windows.PROCESS_SET_QUOTA)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)

	// 1) Default low priority + EcoQoS without restarting probe.
	pol := defaultChromePolicy()
	res := cc.reconcile([]process{probe.p}, pol)
	r := res[probe.p.pid]
	if !r.Managed || r.CPULimited || r.State != "低优 · EcoQoS" {
		t.Fatalf("unexpected reconcile result for default policy: %+v", r)
	}
	if mp, err := getProcessMemoryPriority(h); err != nil || mp != 2 {
		t.Fatalf("memory priority = %d (err=%v), want 2", mp, err)
	}
	if pc, err := windows.GetPriorityClass(h); err != nil || pc != windows.BELOW_NORMAL_PRIORITY_CLASS {
		t.Fatalf("priority class = 0x%x (err=%v), want BELOW_NORMAL", pc, err)
	}
	eco, ecoOK := getProcessEcoQoS(h)
	t.Logf("EcoQoS after enable: enabled=%v supported=%v", eco, ecoOK)
	if ecoOK && !eco {
		t.Fatal("expected EcoQoS enabled on probe subprocess")
	}

	// Simulate Chrome resetting its own memory priority back to Normal(5); reconcile must re-enforce 2.
	if err := setProcessMemoryPriority(h, memoryPriorityNormal); err != nil {
		t.Fatal(err)
	}
	cc.reconcile([]process{probe.p}, pol)
	if mp, err := getProcessMemoryPriority(h); err != nil || mp != 2 {
		t.Fatalf("reconcile failed to counter Chrome memory priority reset: got %d (err=%v)", mp, err)
	}

	// 2) VeryLow(1) + Idle + Hard WorkingSet cap (48 MiB).
	polHard := chromePolicy{
		Enabled:          true,
		MemoryPriority:   1,
		CPUPriority:      "idle",
		EcoQoS:           true,
		WorkingSetMaxMiB: 48,
		HardWorkingSet:   true,
		CPUPercent:       100,
		DirPatterns:      defaultChromeDirPatterns(),
	}
	res = cc.reconcile([]process{probe.p}, polHard)
	r = res[probe.p.pid]
	if !r.Managed || !strings.Contains(r.State, "极低") || !strings.Contains(r.State, "物理≤48MiB") {
		t.Fatalf("unexpected hard WS state: %+v", r)
	}
	if mp, err := getProcessMemoryPriority(h); err != nil || mp != 1 {
		t.Fatalf("memory priority = %d (err=%v), want 1", mp, err)
	}
	if pc, err := windows.GetPriorityClass(h); err != nil || pc != windows.IDLE_PRIORITY_CLASS {
		t.Fatalf("priority class = 0x%x (err=%v), want IDLE", pc, err)
	}
	_, curMaxWS, curWSFlags, ok := getProcessWorkingSetSizeEx(h)
	if !ok {
		t.Fatal("GetProcessWorkingSetSizeEx failed")
	}
	if curMaxWS != 48<<20 || (curWSFlags&windows.QUOTA_LIMITS_HARDWS_MAX_ENABLE) == 0 {
		t.Fatalf("hard WS not applied: max=%d flags=0x%x", curMaxWS, curWSFlags)
	}

	// 3) Clear WorkingSet cap (WorkingSetMaxMiB=0) and verify working set is NOT locked dead.
	polNoWS := polHard
	polNoWS.WorkingSetMaxMiB = 0
	cc.reconcile([]process{probe.p}, polNoWS)
	_, _, curWSFlags, ok = getProcessWorkingSetSizeEx(h)
	if !ok {
		t.Fatal("GetProcessWorkingSetSizeEx failed after clearing cap")
	}
	if (curWSFlags & windows.QUOTA_LIMITS_HARDWS_MAX_ENABLE) != 0 {
		t.Fatalf("hard WS max flag should be cleared, got flags=0x%x", curWSFlags)
	}
	// Allocate and touch 64 MiB to prove working set expands freely past the previous 48 MiB hard cap.
	if reply := probe.send(t, "touch:64"); !strings.HasPrefix(reply, "touched:") {
		t.Fatalf("probe touch failed: %q", reply)
	}
	wsBeforeTrim, ok := getProcessWorkingSetBytes(h)
	if !ok || wsBeforeTrim < 56<<20 {
		t.Fatalf("expected working set to grow freely above 56 MiB after clearing hard cap, got %.1f MiB (ok=%v)", float64(wsBeforeTrim)/(1<<20), ok)
	}

	// 4) Trim working set and verify physical memory drops cleanly without crashing probe.
	probe.p.workingSet = wsBeforeTrim
	trimRes := cc.trim([]process{probe.p})
	if trimRes.Processes != 1 || trimRes.Trimmed != 1 || trimRes.Errors != 0 {
		t.Fatalf("unexpected trim result: %+v", trimRes)
	}
	if !(trimRes.AfterGiB < trimRes.BeforeGiB) {
		t.Fatalf("expected AfterGiB < BeforeGiB after trim, got before=%.4f after=%.4f", trimRes.BeforeGiB, trimRes.AfterGiB)
	}
	if reply := probe.send(t, "ping"); reply != "pong" {
		t.Fatalf("probe unhealthy after trim: %q", reply)
	}
	t.Logf("trim verified: %.4f GiB -> %.4f GiB", trimRes.BeforeGiB, trimRes.AfterGiB)

	// 5) Disable policy -> must fully restore Normal(5) / NORMAL_PRIORITY_CLASS / EcoQoS off / no hard WS.
	polOff := polNoWS
	polOff.Enabled = false
	res = cc.reconcile([]process{probe.p}, polOff)
	if res[probe.p.pid].Managed || res[probe.p.pid].State != "仅观察" {
		t.Fatalf("disabled reconcile result unexpected: %+v", res[probe.p.pid])
	}
	if mp, err := getProcessMemoryPriority(h); err != nil || mp != memoryPriorityNormal {
		t.Fatalf("restored memory priority = %d (err=%v), want 5", mp, err)
	}
	if pc, err := windows.GetPriorityClass(h); err != nil || pc != windows.NORMAL_PRIORITY_CLASS {
		t.Fatalf("restored priority class = 0x%x (err=%v), want NORMAL", pc, err)
	}
	ecoAfter, ecoAfterOK := getProcessEcoQoS(h)
	t.Logf("EcoQoS after disable: enabled=%v supported=%v", ecoAfter, ecoAfterOK)
	if ecoAfterOK && ecoAfter {
		t.Fatal("expected EcoQoS restored to off")
	}
	_, _, curWSFlags, ok = getProcessWorkingSetSizeEx(h)
	if !ok || (curWSFlags&windows.QUOTA_LIMITS_HARDWS_MAX_ENABLE) != 0 {
		t.Fatalf("expected hard WS cleared on restore: ok=%v flags=0x%x", ok, curWSFlags)
	}
	if len(cc.managed) != 0 || len(cc.nested) != 0 {
		t.Fatalf("expected controller maps empty after disable: managed=%d nested=%d", len(cc.managed), len(cc.nested))
	}
}

func queryJobCPUAndMem(t *testing.T, j *job) (cpuControl, windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION) {
	t.Helper()
	var cpu cpuControl
	if err := windows.QueryInformationJobObject(j.handle, windows.JobObjectCpuRateControlInformation, uintptr(unsafe.Pointer(&cpu)), uint32(unsafe.Sizeof(cpu)), nil); err != nil {
		t.Fatalf("QueryInformationJobObject(CpuRate): %v", err)
	}
	var mem windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	if err := windows.QueryInformationJobObject(j.handle, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&mem)), uint32(unsafe.Sizeof(mem)), nil); err != nil {
		t.Fatalf("QueryInformationJobObject(ExtendedLimit): %v", err)
	}
	return cpu, mem
}

func TestChromePolicySandboxedNestedJobsAndCleanup(t *testing.T) {
	// Simulate browser process (outside sandbox) plus two renderer processes each already inside
	// a separate Chrome sandbox Job Object.
	sandboxA, err := newJob("")
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(sandboxA.handle)
	sandboxB, err := newJob("")
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(sandboxB.handle)

	browser := startChromeProbe(t)
	childA := startChromeProbe(t)
	childB := startChromeProbe(t)

	if err := sandboxA.attach(childA.p); err != nil {
		t.Fatalf("attach childA to sandboxA: %v", err)
	}
	if err := sandboxB.attach(childB.p); err != nil {
		t.Fatalf("attach childB to sandboxB: %v", err)
	}

	cc, err := newChromeControllerWithName("")
	if err != nil {
		t.Fatal(err)
	}
	defer cc.Close()

	// 1) Apply 20% CPU cap across browser + two sandboxed children.
	pol := chromePolicy{
		Enabled:        true,
		MemoryPriority: 2,
		CPUPriority:    "below_normal",
		EcoQoS:         false,
		CPUPercent:     20,
		DirPatterns:    defaultChromeDirPatterns(),
	}
	res := cc.reconcile([]process{browser.p, childA.p, childB.p}, pol)
	for _, p := range []process{browser.p, childA.p, childB.p} {
		r := res[p.pid]
		if !r.Managed || !r.CPULimited {
			t.Fatalf("pid %d expected Managed & CPULimited, got %+v", p.pid, r)
		}
		if r.State != "低优 · CPU≤20%" {
			t.Fatalf("pid %d State = %q, want %q", p.pid, r.State, "低优 · CPU≤20%")
		}
	}

	// Browser should be in sharedJob; both sandboxed children must fall back to dedicated nested jobs.
	sharedCPU, sharedMem := queryJobCPUAndMem(t, cc.sharedJob)
	if sharedCPU != (cpuControl{5, 2000}) {
		t.Fatalf("sharedJob cpu = %+v, want {5 2000}", sharedCPU)
	}
	if (sharedMem.BasicLimitInformation.LimitFlags & windows.JOB_OBJECT_LIMIT_JOB_MEMORY) != 0 {
		t.Fatal("sharedJob must NEVER set JOB_OBJECT_LIMIT_JOB_MEMORY")
	}
	if len(cc.nested) != 2 {
		t.Fatalf("expected 2 dedicated nested jobs for sandboxed children, got %d", len(cc.nested))
	}
	for _, pid := range []uint32{childA.p.pid, childB.p.pid} {
		nj, ok := cc.nested[pid]
		if !ok || nj.job == nil {
			t.Fatalf("missing nested job for sandboxed pid %d", pid)
		}
		nCPU, nMem := queryJobCPUAndMem(t, nj.job)
		if nCPU != (cpuControl{5, 2000}) {
			t.Fatalf("nested job for pid %d cpu = %+v, want {5 2000}", pid, nCPU)
		}
		if (nMem.BasicLimitInformation.LimitFlags & windows.JOB_OBJECT_LIMIT_JOB_MEMORY) != 0 {
			t.Fatalf("nested job for pid %d must NEVER set JOB_OBJECT_LIMIT_JOB_MEMORY", pid)
		}
	}

	// 2) Update CPU rate to 35% -> sharedJob and both nested jobs update in place.
	pol.CPUPercent = 35
	cc.reconcile([]process{browser.p, childA.p, childB.p}, pol)
	sharedCPU, _ = queryJobCPUAndMem(t, cc.sharedJob)
	if sharedCPU != (cpuControl{5, 3500}) {
		t.Fatalf("updated sharedJob cpu = %+v, want {5 3500}", sharedCPU)
	}
	for _, pid := range []uint32{childA.p.pid, childB.p.pid} {
		nCPU, _ := queryJobCPUAndMem(t, cc.nested[pid].job)
		if nCPU != (cpuControl{5, 3500}) {
			t.Fatalf("updated nested job for pid %d cpu = %+v, want {5 3500}", pid, nCPU)
		}
	}

	// 3) Exit childA -> next reconcile must close and remove childA's nested job handle.
	childA.stop()
	cc.reconcile([]process{browser.p, childB.p}, pol)
	if len(cc.nested) != 1 {
		t.Fatalf("expected exited childA nested job cleaned up, got len(nested)=%d", len(cc.nested))
	}
	if _, exists := cc.nested[childA.p.pid]; exists {
		t.Fatal("childA nested job still present after exit")
	}

	// 4) Clear CPU limit via CPUPercent=100 -> sharedJob rate cleared and all nested job handles released.
	pol.CPUPercent = 100
	res = cc.reconcile([]process{browser.p, childB.p}, pol)
	if res[browser.p.pid].CPULimited || res[childB.p.pid].CPULimited {
		t.Fatalf("expected CPULimited=false at 100%%: %+v", res)
	}
	sharedCPU, _ = queryJobCPUAndMem(t, cc.sharedJob)
	if sharedCPU.Flags != 0 {
		t.Fatalf("sharedJob cpu flags should be 0 at 100%%, got %+v", sharedCPU)
	}
	if len(cc.nested) != 0 {
		t.Fatalf("expected all nested job handles closed at 100%%, got %d", len(cc.nested))
	}

	// 5) Re-enable CPU cap (25%) on surviving sandboxed childB, then restoreAll().
	pol.CPUPercent = 25
	res = cc.reconcile([]process{browser.p, childB.p}, pol)
	if !res[childB.p.pid].CPULimited || len(cc.nested) != 1 {
		t.Fatalf("expected re-enabling CPU cap on childB to succeed: res=%+v nested=%d", res[childB.p.pid], len(cc.nested))
	}
	nCPU, _ := queryJobCPUAndMem(t, cc.nested[childB.p.pid].job)
	if nCPU != (cpuControl{5, 2500}) {
		t.Fatalf("re-enabled nested job cpu = %+v, want {5 2500}", nCPU)
	}

	if err := cc.restoreAll(); err != nil {
		t.Fatalf("restoreAll failed: %v", err)
	}
	sharedCPU, _ = queryJobCPUAndMem(t, cc.sharedJob)
	if sharedCPU.Flags != 0 || len(cc.nested) != 0 || len(cc.managed) != 0 {
		t.Fatalf("restoreAll left residual state: sharedCPU=%+v nested=%d managed=%d", sharedCPU, len(cc.nested), len(cc.managed))
	}
	// Surviving processes must remain healthy (no KILL_ON_JOB_CLOSE).
	if browser.send(t, "ping") != "pong" || childB.send(t, "ping") != "pong" {
		t.Fatal("processes should remain alive and responsive after clearing/closing nested jobs")
	}
}
