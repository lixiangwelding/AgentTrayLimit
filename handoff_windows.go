package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The last user-mode handle also owns the job's name. Keep that handle
// reachable until the next controller has opened the same kernel object.
func leaseFile() (string, error) {
	base, e := os.UserCacheDir()
	if e != nil {
		return "", e
	}
	var session uint32
	if e = windows.ProcessIdToSessionId(uint32(os.Getpid()), &session); e != nil {
		return "", e
	}
	return filepath.Join(base, "AgentTrayLimit", fmt.Sprintf("lease-%d", session)), nil
}
func takeLease(path string) (bool, error) {
	data, e := os.ReadFile(path)
	if errors.Is(e, os.ErrNotExist) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	id, e := hex.DecodeString(string(data))
	if e != nil || len(id) != 16 {
		return false, errors.New("托管记录无效")
	}
	name, _ := windows.UTF16PtrFromString("Local\\AgentTrayLimit.Resume." + string(data))
	event, e := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, name)
	if errors.Is(e, windows.ERROR_FILE_NOT_FOUND) {
		return false, os.Remove(path)
	}
	if e != nil {
		return false, e
	}
	defer windows.CloseHandle(event)
	if e = os.Remove(path); e != nil {
		return false, e
	}
	if e = windows.SetEvent(event); e != nil {
		return false, e
	}
	return true, nil
}
func handoff(j *job, path string) error {
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	return handoffUsing(j, path, exe, nil)
}
func handoffUsing(j *job, path, exe string, prefix []string) error {
	var nonce [16]byte
	rand.Read(nonce[:])
	id := hex.EncodeToString(nonce[:])
	name, _ := windows.UTF16PtrFromString("Local\\AgentTrayLimit.Resume." + id)
	attrs := &windows.SecurityAttributes{InheritHandle: 1}
	attrs.Length = uint32(unsafe.Sizeof(*attrs))
	event, e := windows.CreateEvent(attrs, 1, 0, name)
	if e != nil {
		return e
	}
	defer windows.CloseHandle(event)
	var handle windows.Handle
	self := windows.CurrentProcess()
	if e = windows.DuplicateHandle(self, j.handle, self, &handle, 0, true, windows.DUPLICATE_SAME_ACCESS); e != nil {
		return e
	}
	defer windows.CloseHandle(handle)
	if e = os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return e
	}
	if e = os.WriteFile(path+".tmp", []byte(id), 0600); e != nil {
		return e
	}
	if e = os.Rename(path+".tmp", path); e != nil {
		return e
	}
	args := append(prefix, "--hold-job", fmt.Sprint(uintptr(handle)), fmt.Sprint(uintptr(event)))
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, AdditionalInheritedHandles: []syscall.Handle{syscall.Handle(handle), syscall.Handle(event)}}
	if e = cmd.Start(); e != nil {
		os.Remove(path)
		return e
	}
	return cmd.Process.Release()
}
func holdJob(args []string) error {
	if len(args) != 2 {
		return errors.New("missing lease handles")
	}
	a, e := strconv.ParseUint(args[0], 10, 64)
	if e != nil {
		return e
	}
	b, e := strconv.ParseUint(args[1], 10, 64)
	if e != nil {
		return e
	}
	h, event := windows.Handle(a), windows.Handle(b)
	defer windows.CloseHandle(h)
	defer windows.CloseHandle(event)
	// No scanning. Once all members exit the kernel no longer needs a quota.
	for {
		var info struct {
			Times                             [4]int64
			Faults, Total, Active, Terminated uint32
		}
		if e = windows.QueryInformationJobObject(h, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil); e != nil {
			return e
		}
		if info.Active == 0 {
			return nil
		}
		state, e := windows.WaitForSingleObject(event, 15000)
		if e != nil {
			return e
		}
		if state == windows.WAIT_OBJECT_0 {
			return nil
		}
	}
}
