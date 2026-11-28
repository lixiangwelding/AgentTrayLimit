package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestHoldHelper(t *testing.T) {
	for i, s := range os.Args {
		if s == "--hold-job" {
			if e := holdJob(os.Args[i+1:]); e != nil {
				t.Fatal(e)
			}
			return
		}
	}
}

func TestExitReopenRelease(t *testing.T) {
	name := fmt.Sprintf("Local\\AgentTrayLimit.Test.%d.%d", os.Getpid(), time.Now().UnixNano())
	lease := filepath.Join(t.TempDir(), "lease")
	j, e := newJob(name)
	if e != nil {
		t.Fatal(e)
	}
	a, b := startProbe(t), startProbe(t)
	for _, p := range []*probe{a, b} {
		if e = j.attach(p.p); e != nil {
			t.Fatal(e)
		}
	}
	if e = j.apply(quota{12.5, 0}); e != nil {
		t.Fatal(e)
	}
	var usage [2]uint64
	if e = queryUsageForTest(j, &usage); e != nil {
		t.Fatal(e)
	}
	if e = j.memory(uintptr(usage[0]) + 96<<20); e != nil {
		t.Fatal(e)
	}
	if e = handoffUsing(j, lease, os.Args[0], []string{"-test.run=^TestHoldHelper$", "--"}); e != nil {
		t.Fatal(e)
	}
	windows.CloseHandle(j.handle)
	a.expect(t, "allocated")
	b.expect(t, "refused")
	j, e = newJob(name)
	if e != nil {
		t.Fatal(e)
	}
	defer windows.CloseHandle(j.handle)
	active, e := takeLease(lease)
	if e != nil || !active {
		t.Fatal(active, e)
	}
	h, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, b.p.pid)
	if e != nil {
		t.Fatal(e)
	}
	defer windows.CloseHandle(h)
	if ok, e := j.contains(h); e != nil || !ok {
		t.Fatal("original job lost", e)
	}
	var cpu cpuControl
	if e = windows.QueryInformationJobObject(j.handle, windows.JobObjectCpuRateControlInformation, uintptr(unsafe.Pointer(&cpu)), 8, nil); e != nil || cpu.Rate != 1250 {
		t.Fatal("CPU after reopen", cpu, e)
	}
	if e = j.clear(); e != nil {
		t.Fatal(e)
	}
	b.expect(t, "allocated")
}
func queryUsageForTest(j *job, usage *[2]uint64) error {
	return windows.QueryInformationJobObject(j.handle, 28, uintptr(unsafe.Pointer(usage)), 16, nil)
}
