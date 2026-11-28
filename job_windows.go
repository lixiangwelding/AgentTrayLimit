package main

import (
	"errors"
	"fmt"
	"math"
	"unsafe"

	"golang.org/x/sys/windows"
)

type quota struct {
	CPU       float64
	MemoryGiB float64
}
type cpuControl struct{ Flags, Rate uint32 }
type job struct{ handle windows.Handle }

func newJob(name string) (*job, error) {
	var ptr *uint16
	if name != "" {
		var err error
		ptr, err = windows.UTF16PtrFromString(name)
		if err != nil {
			return nil, err
		}
	}
	h, e := windows.CreateJobObject(nil, ptr)
	if e != nil {
		return nil, e
	}
	return &job{h}, nil
}
func (j *job) cpu(percent float64) error {
	var info cpuControl
	if percent == 0 {
		if e := windows.QueryInformationJobObject(j.handle, windows.JobObjectCpuRateControlInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil); e != nil {
			return e
		}
		if info.Flags == 0 {
			return nil
		}
		info = cpuControl{}
	}
	if percent > 0 {
		info = cpuControl{5, uint32(math.Round(percent * 100))}
	}
	_, e := windows.SetInformationJobObject(j.handle, windows.JobObjectCpuRateControlInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	return e
}
func (j *job) memory(bytes uintptr) error {
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	if bytes > 0 {
		info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_JOB_MEMORY
		info.JobMemoryLimit = bytes
	}
	_, e := windows.SetInformationJobObject(j.handle, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	return e
}

// Clear both controls even when the first call fails. No kill-on-close flag is used.
func (j *job) clear() error { return errors.Join(j.cpu(0), j.memory(0)) }
func (q quota) validate() error {
	if !(q.CPU >= 0.01 && q.CPU <= 100) || math.Abs(q.CPU*100-math.Round(q.CPU*100)) > 1e-8 {
		return errors.New("CPU 请输入 0.01–100，最多两位小数")
	}
	bytes := q.MemoryGiB * (1 << 30)
	if !(bytes >= 0 && bytes < float64(math.MaxInt64)) || (bytes > 0 && bytes < 1) {
		return errors.New("内存请输入有效的 GiB 数值，0 表示不限")
	}
	return nil
}
func (j *job) apply(q quota) error {
	if e := q.validate(); e != nil {
		return e
	}
	rate := q.CPU
	if rate == 100 {
		rate = 0
	}
	if e := j.cpu(rate); e != nil {
		return fmt.Errorf("CPU: %w", e)
	}
	return j.memory(uintptr(math.Round(q.MemoryGiB * (1 << 30))))
}

var isInJob = windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob")

func (j *job) contains(h windows.Handle) (bool, error) {
	var present int32
	ok, _, e := isInJob.Call(uintptr(h), uintptr(j.handle), uintptr(unsafe.Pointer(&present)))
	if ok == 0 {
		return false, e
	}
	return present != 0, nil
}
func (j *job) attach(p process) error {
	h, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, p.pid)
	if e != nil {
		return e
	}
	defer windows.CloseHandle(h)
	var birth, end, k, u windows.Filetime
	if e = windows.GetProcessTimes(h, &birth, &end, &k, &u); e != nil {
		return e
	}
	if int64(birth.HighDateTime)<<32|int64(birth.LowDateTime) != p.birth {
		return errors.New("进程已更换")
	}
	yes, e := j.contains(h)
	if e != nil || yes {
		return e
	}
	return windows.AssignProcessToJobObject(j.handle, h)
}
