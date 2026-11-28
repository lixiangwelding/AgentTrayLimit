package main

import (
	"errors"
	"golang.org/x/sys/windows"
	"os"
	"sort"
	"strings"
	"unsafe"
)

type process struct {
	pid, parent uint32
	birth       int64
	name        string
}

func snapshot() (map[uint32]process, error) {
	var session uint32
	if e := windows.ProcessIdToSessionId(uint32(os.Getpid()), &session); e != nil {
		return nil, e
	}
	for size := uint32(512 << 10); size <= 128<<20; {
		buf := make([]byte, size)
		var used uint32
		e := windows.NtQuerySystemInformation(windows.SystemProcessInformation, unsafe.Pointer(&buf[0]), size, &used)
		if errors.Is(e, windows.STATUS_INFO_LENGTH_MISMATCH) {
			size = max(size*2, used+65536)
			continue
		}
		if e != nil {
			return nil, e
		}
		result := map[uint32]process{}
		for off := uint32(0); off < used; {
			info := (*windows.SYSTEM_PROCESS_INFORMATION)(unsafe.Pointer(&buf[off]))
			if info.SessionID == session {
				p := process{uint32(info.UniqueProcessID), uint32(info.InheritedFromUniqueProcessID), info.CreateTime, info.ImageName.String()}
				result[p.pid] = p
			}
			if info.NextEntryOffset == 0 {
				break
			}
			off += info.NextEntryOffset
		}
		return result, nil
	}
	return nil, errors.New("进程快照过大")
}
func agentRoot(name string) bool {
	switch strings.ToLower(name) {
	case "antigravity.exe", "claude.exe", "codex.exe", "agy.exe":
		return true
	}
	return false
}
func targets(all map[uint32]process, self uint32) []process {
	var found []process
	for _, p := range all {
		agent := false
		for cur, hops := p, 0; hops <= len(all); hops++ {
			if cur.pid == self {
				agent = false
				break
			}
			agent = agent || agentRoot(cur.name)
			parent, ok := all[cur.parent]
			if !ok || parent.pid == cur.pid || parent.birth > cur.birth {
				break
			}
			cur = parent
		}
		if agent {
			found = append(found, p)
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].birth < found[j].birth })
	return found
}
