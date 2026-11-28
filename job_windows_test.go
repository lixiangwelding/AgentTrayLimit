package main

import (
	"bufio"
	"context"
	"fmt"
	"golang.org/x/sys/windows"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
	"unsafe"
)

func TestProbe(t *testing.T) {
	if os.Getenv("AGENTTRAY_TEST_PROBE") != "1" {
		return
	}
	fmt.Println("ready")
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		_, e := windows.VirtualAlloc(0, 64<<20, windows.MEM_COMMIT|windows.MEM_RESERVE, windows.PAGE_READWRITE)
		if e != nil {
			fmt.Println("refused")
		} else {
			fmt.Println("allocated")
		}
	}
}

type probe struct {
	p      process
	input  io.WriteCloser
	output *bufio.Scanner
}

func startProbe(t *testing.T) *probe {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestProbe$")
	cmd.Env = append(os.Environ(), "AGENTTRAY_TEST_PROBE=1")
	in, e := cmd.StdinPipe()
	if e != nil {
		t.Fatal(e)
	}
	out, e := cmd.StdoutPipe()
	if e != nil {
		t.Fatal(e)
	}
	if e = cmd.Start(); e != nil {
		cancel()
		t.Fatal(e)
	}
	t.Cleanup(func() { in.Close(); cmd.Wait(); cancel() })
	scanner := bufio.NewScanner(out)
	if !scanner.Scan() || scanner.Text() != "ready" {
		t.Fatal("helper startup")
	}
	all, e := snapshot()
	if e != nil {
		t.Fatal(e)
	}
	return &probe{all[uint32(cmd.Process.Pid)], in, scanner}
}
func (p *probe) expect(t *testing.T, want string) {
	t.Helper()
	fmt.Fprintln(p.input, "allocate")
	if !p.output.Scan() || p.output.Text() != want {
		t.Fatalf("allocation: got %q, want %q", p.output.Text(), want)
	}
}
func TestSharedKernelQuotaAndRestore(t *testing.T) {
	j, e := newJob("")
	if e != nil {
		t.Fatal(e)
	}
	defer windows.CloseHandle(j.handle)
	defer j.clear()
	if e = j.clear(); e != nil {
		t.Fatalf("clear newly created job: %v", e)
	}
	a, b := startProbe(t), startProbe(t)
	for _, p := range []*probe{a, b} {
		if e = j.attach(p.p); e != nil {
			t.Fatal(e)
		}
	}
	if e = j.apply(quota{20, 0}); e != nil {
		t.Fatal(e)
	}
	var cpu cpuControl
	readCPU := func() {
		t.Helper()
		if e := windows.QueryInformationJobObject(j.handle, windows.JobObjectCpuRateControlInformation, uintptr(unsafe.Pointer(&cpu)), 8, nil); e != nil {
			t.Fatal(e)
		}
	}
	readCPU()
	if cpu != (cpuControl{5, 2000}) {
		t.Fatal(cpu)
	}
	if e = j.apply(quota{100, 1}); e != nil {
		t.Fatal(e)
	}
	readCPU()
	if cpu.Flags != 0 {
		t.Fatal("100% should clear only CPU cap", cpu)
	}
	var mem windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	if e = windows.QueryInformationJobObject(j.handle, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&mem)), uint32(unsafe.Sizeof(mem)), nil); e != nil || mem.JobMemoryLimit != 1<<30 {
		t.Fatal("memory cap at 100%", e, mem.JobMemoryLimit)
	}
	if e = j.apply(quota{12.53, 6.5}); e != nil {
		t.Fatal(e)
	}
	readCPU()
	if cpu.Rate != 1253 {
		t.Fatal(cpu)
	}
	if e = windows.QueryInformationJobObject(j.handle, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&mem)), uint32(unsafe.Sizeof(mem)), nil); e != nil || mem.JobMemoryLimit != 13*(1<<29) {
		t.Fatal("fractional GiB", e, mem.JobMemoryLimit)
	}
	var usage [2]uint64
	if e = windows.QueryInformationJobObject(j.handle, 28, uintptr(unsafe.Pointer(&usage)), 16, nil); e != nil {
		t.Fatal(e)
	}
	t.Logf("shared commit baseline %d MiB, allowing another 96 MiB", usage[0]>>20)
	if e = j.memory(uintptr(usage[0]) + (96 << 20)); e != nil {
		t.Fatal(e)
	}
	a.expect(t, "allocated")
	b.expect(t, "refused")
	if e = j.clear(); e != nil {
		t.Fatal(e)
	}
	readCPU()
	if cpu.Flags != 0 {
		t.Fatal(cpu)
	}
	b.expect(t, "allocated")
}
func TestProcessSelection(t *testing.T) {
	all := map[uint32]process{1: {pid: 1, parent: 0, birth: 2, name: "codex.exe"}, 2: {pid: 2, parent: 1, birth: 3, name: "node.exe"}, 3: {pid: 3, parent: 1, birth: 1, name: "game.exe"}, 4: {pid: 4, parent: 0, birth: 1, name: "node.exe"}, 5: {pid: 5, parent: 1, birth: 3, name: "tray.exe"}, 6: {pid: 6, parent: 5, birth: 5, name: "child.exe"}, 7: {pid: 7, parent: 0, birth: 4, name: "Claude.exe"}, 8: {pid: 8, parent: 0, birth: 4, name: "Antigravity.exe"}}
	for _, id := range []uint32{1, 7, 8} {
		p := all[id]
		p.identity = identity{p.name, "fixture"}
		all[id] = p
	}
	result := map[uint32]bool{}
	for _, p := range targets(all, 5) {
		result[p.pid] = true
	}
	if len(result) != 4 || !result[1] || !result[2] || !result[7] || !result[8] {
		t.Fatal(result)
	}
}
func TestLiveDiscoveryReadOnly(t *testing.T) {
	all, e := snapshot()
	if e != nil {
		t.Fatal(e)
	}
	counts := map[string]int{}
	for _, p := range targets(all, uint32(os.Getpid())) {
		if candidate(p.name) {
			counts[strings.ToLower(p.name)]++
		}
	}
	t.Logf("matching executables: %v", counts)
}
func TestCustomQuotaValidationAndPersistence(t *testing.T) {
	for _, q := range []quota{{0, 0}, {100.01, 1}, {12.345, 1}, {20, -1}} {
		if q.validate() == nil {
			t.Fatalf("accepted invalid quota %+v", q)
		}
	}
	t.Setenv("APPDATA", t.TempDir())
	q := quota{12.53, 6.5}
	if e := save(q); e != nil {
		t.Fatal(e)
	}
	if got := preferences(); got != q {
		t.Fatalf("custom quota round trip: %+v", got)
	}
}
