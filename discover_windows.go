package main

import (
	"errors"
	"fmt"
	"golang.org/x/sys/windows"
	"os"
	"sort"

	"unsafe"
)

type process struct {
	pid, parent uint32
	birth       int64
	name        string
	ticks       int64
	commit      uint64
	workingSet  uint64
	identity    identity
	path        string
}

func snapshot() (map[uint32]process, error) {
	return snapshotWithPatterns(defaultChromeDirPatterns())
}

func snapshotWithPatterns(patterns []string) (map[uint32]process, error) {
	chromePatterns := cleanChromeDirPatterns(patterns)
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
				p := process{
					pid:        uint32(info.UniqueProcessID),
					parent:     uint32(info.InheritedFromUniqueProcessID),
					birth:      info.CreateTime,
					name:       info.ImageName.String(),
					ticks:      info.KernelTime + info.UserTime,
					commit:     uint64(info.PrivatePageCount),
					workingSet: uint64(info.WorkingSetSize),
				}
				if candidate(p.name) {
					p.identity, p.path = identify(p)
				} else if isChromeExecutable(p.name) {
					p.identity, p.path = identifyChrome(p, chromePatterns)
				}
				result[p.pid] = p
			}
			if info.NextEntryOffset == 0 {
				break
			}
			off += info.NextEntryOffset
		}
		pruneChromeMetaCache(result)
		return result, nil
	}
	return nil, errors.New("进程快照过大")
}
func targets(all map[uint32]process, self uint32) []process {
	var found []process
	for _, p := range all {
		var owner identity
		for cur, hops := p, 0; hops <= len(all); hops++ {
			if cur.pid == self {
				owner = identity{}
				break
			}
			if owner.App == "" && cur.identity.App != "" {
				owner = cur.identity
				if cur.pid != p.pid {
					owner.Evidence = fmt.Sprintf("继承 %s · PID %d", cur.name, cur.pid)
				}
			}
			parent, ok := all[cur.parent]
			if !ok || parent.pid == cur.pid || parent.birth > cur.birth {
				break
			}
			cur = parent
		}
		if owner.App != "" {
			p.identity = owner
			found = append(found, p)
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].birth < found[j].birth })
	return found
}
