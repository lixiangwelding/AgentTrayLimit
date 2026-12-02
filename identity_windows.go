package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const appPipelineChrome = "PipelineChrome"

type identity struct{ App, Evidence string }

var familyName = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetPackageFamilyName")

type processKey struct {
	pid   uint32
	birth int64
}

type chromeMeta struct {
	path    string
	cmdLine string
}

var (
	chromeMetaMu    sync.Mutex
	chromeMetaCache = map[processKey]chromeMeta{}
)

func candidate(name string) bool {
	switch strings.ToLower(name) {
	case "chatgpt.exe", "codex.exe", "claude.exe", "antigravity.exe", "agy.exe", "language_server.exe", "codex-code-mode-host.exe", "codex-computer-use-swift.exe":
		return true
	}
	return false
}

func isChromeExecutable(name string) bool {
	return strings.EqualFold(name, "chrome.exe")
}

func rootIdentity(name, path, family string) identity {
	n := strings.ToLower(name)
	switch strings.ToLower(family) {
	case "openai.codex_2p2nqsd0c76g0":
		return identity{"Codex", "Windows 包 · " + family}
	case "claude_pzs8sxrjxfjjc":
		return identity{"Claude", "Windows 包 · " + family}
	case "openai.chatgpt-desktop_2p2nqsd0c76g0", "openai.chatgpt_2p2nqsd0c76g0":
		return identity{"ChatGPT", "Windows 包 · " + family}
	}
	p := strings.ToLower(filepath.Clean(path))
	for _, base := range []string{os.Getenv("ProgramFiles"), filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs")} {
		if base != "" && strings.HasPrefix(p, strings.ToLower(filepath.Join(base, "Antigravity"))+"\\") && (n == "antigravity.exe" || n == "agy.exe" || n == "language_server.exe") {
			return identity{"Antigravity", "Antigravity 安装目录"}
		}
	}
	home, _ := os.UserHomeDir()
	if n == "claude.exe" && (strings.EqualFold(path, filepath.Join(home, ".local", "bin", "claude.exe")) || strings.Contains(p, "\\node_modules\\@anthropic-ai\\claude-code\\")) {
		return identity{"Claude", "Claude CLI 安装路径"}
	}
	if n == "codex.exe" && (strings.Contains(p, "\\node_modules\\@openai\\codex") && strings.Contains(p, "\\vendor\\")) {
		return identity{"Codex", "Codex CLI 安装路径"}
	}
	return identity{}
}
func identify(p process) (identity, string) {
	h, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, p.pid)
	if e != nil {
		return identity{}, ""
	}
	defer windows.CloseHandle(h)
	var b, k, u, end windows.Filetime
	if windows.GetProcessTimes(h, &b, &end, &k, &u) != nil || int64(b.HighDateTime)<<32|int64(b.LowDateTime) != p.birth {
		return identity{}, ""
	}
	path := make([]uint16, 32768)
	length := uint32(len(path))
	var image string
	if windows.QueryFullProcessImageName(h, 0, &path[0], &length) == nil {
		image = windows.UTF16ToString(path[:length])
	}
	var buf [256]uint16
	length = uint32(len(buf))
	family := ""
	rc, _, _ := familyName.Call(uintptr(h), uintptr(unsafe.Pointer(&length)), uintptr(unsafe.Pointer(&buf[0])))
	if rc == 0 {
		family = windows.UTF16ToString(buf[:])
	}
	return rootIdentity(p.name, image, family), image
}

func queryProcessCommandLine(h windows.Handle) (string, error) {
	size := uint32(1024)
	for attempt := 0; attempt < 6; attempt++ {
		buf := make([]byte, size)
		var retLen uint32
		err := windows.NtQueryInformationProcess(h, windows.ProcessCommandLineInformation, unsafe.Pointer(&buf[0]), size, &retLen)
		if errors.Is(err, windows.STATUS_INFO_LENGTH_MISMATCH) || errors.Is(err, windows.STATUS_BUFFER_TOO_SMALL) || errors.Is(err, windows.STATUS_BUFFER_OVERFLOW) {
			next := max(size*2, retLen+64)
			if next > 1<<20 {
				return "", err
			}
			size = next
			continue
		}
		if err != nil {
			return "", err
		}
		if len(buf) < int(unsafe.Sizeof(windows.NTUnicodeString{})) {
			return "", nil
		}
		us := (*windows.NTUnicodeString)(unsafe.Pointer(&buf[0]))
		if us.Buffer == nil || us.Length == 0 {
			runtime.KeepAlive(buf)
			return "", nil
		}
		s := us.String()
		runtime.KeepAlive(buf)
		return s, nil
	}
	return "", errors.New("进程命令行缓冲区过大")
}

func queryChromeMeta(p process) (chromeMeta, bool) {
	key := processKey{pid: p.pid, birth: p.birth}
	chromeMetaMu.Lock()
	if cached, ok := chromeMetaCache[key]; ok {
		chromeMetaMu.Unlock()
		return cached, true
	}
	chromeMetaMu.Unlock()

	h, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, p.pid)
	if e != nil {
		return chromeMeta{}, false
	}
	defer windows.CloseHandle(h)
	var b, k, u, end windows.Filetime
	if windows.GetProcessTimes(h, &b, &end, &k, &u) != nil || int64(b.HighDateTime)<<32|int64(b.LowDateTime) != p.birth {
		return chromeMeta{}, false
	}
	pathBuf := make([]uint16, 32768)
	length := uint32(len(pathBuf))
	var image string
	if windows.QueryFullProcessImageName(h, 0, &pathBuf[0], &length) == nil {
		image = windows.UTF16ToString(pathBuf[:length])
	}
	cmdLine, cmdErr := queryProcessCommandLine(h)
	meta := chromeMeta{path: image, cmdLine: cmdLine}
	if cmdErr == nil {
		chromeMetaMu.Lock()
		chromeMetaCache[key] = meta
		chromeMetaMu.Unlock()
	}
	return meta, true
}

func pruneChromeMetaCache(live map[uint32]process) {
	chromeMetaMu.Lock()
	for key := range chromeMetaCache {
		p, ok := live[key.pid]
		if !ok || p.birth != key.birth {
			delete(chromeMetaCache, key)
		}
	}
	chromeMetaMu.Unlock()
}

func identifyChrome(p process, patterns []string) (identity, string) {
	meta, ok := queryChromeMeta(p)
	if !ok {
		return identity{}, ""
	}
	return chromeIdentityFromCommandLine(meta.cmdLine, patterns), meta.path
}

// parseWindowsCommandLine parses a Windows process command line following Win32
// CommandLineToArgvW quoting semantics while preserving flag=value pairs cleanly.
func parseWindowsCommandLine(cmdLine string) []string {
	var args []string
	n := len(cmdLine)
	i := 0
	for i < n {
		for i < n && (cmdLine[i] == ' ' || cmdLine[i] == '\t') {
			i++
		}
		if i >= n {
			break
		}
		var b strings.Builder
		inQuotes := false
		for i < n {
			c := cmdLine[i]
			if !inQuotes && (c == ' ' || c == '\t') {
				break
			}
			if c == '\\' {
				slashes := 0
				for i < n && cmdLine[i] == '\\' {
					slashes++
					i++
				}
				if i < n && cmdLine[i] == '"' {
					for k := 0; k < slashes/2; k++ {
						b.WriteByte('\\')
					}
					if slashes%2 == 1 {
						b.WriteByte('"')
					} else {
						inQuotes = !inQuotes
					}
					i++
				} else {
					for k := 0; k < slashes; k++ {
						b.WriteByte('\\')
					}
				}
				continue
			}
			if c == '"' {
				if inQuotes && i+1 < n && cmdLine[i+1] == '"' {
					b.WriteByte('"')
					i += 2
				} else {
					inQuotes = !inQuotes
					i++
				}
				continue
			}
			b.WriteByte(c)
			i++
		}
		args = append(args, b.String())
	}
	return args
}

func cleanExtractedDirValue(val string) string {
	val = strings.TrimSpace(val)
	val = strings.TrimLeft(val, "\"'")
	if idx := strings.IndexByte(val, '"'); idx >= 0 {
		val = val[:idx]
	}
	return strings.Trim(strings.TrimSpace(val), "\"'")
}

func extractChromeUserDataDir(cmdLine string) string {
	args := parseWindowsCommandLine(cmdLine)
	const prefix = "--user-data-dir="
	for i := 1; i < len(args); i++ {
		arg := args[i]
		lower := strings.ToLower(arg)
		if strings.HasPrefix(lower, prefix) {
			return cleanExtractedDirValue(arg[len(prefix):])
		}
		if lower == "--user-data-dir" && i+1 < len(args) {
			return cleanExtractedDirValue(args[i+1])
		}
	}
	return ""
}

func shortChromeDirName(rawPath, fallback string) string {
	s := strings.Trim(strings.TrimSpace(rawPath), "\"'")
	s = strings.TrimRight(s, "\\/")
	if s == "" {
		return fallback
	}
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == '\\' || r == '/' })
	for i := len(parts) - 1; i >= 0; i-- {
		seg := strings.TrimSpace(parts[i])
		if seg == "" || seg == "." || seg == ".." || strings.HasSuffix(seg, ":") {
			continue
		}
		return seg
	}
	return fallback
}

func chromeIdentityFromCommandLine(cmdLine string, patterns []string) identity {
	if cmdLine == "" || len(patterns) == 0 {
		return identity{}
	}
	var cleaned []string
	for _, pat := range patterns {
		if p := strings.TrimSpace(pat); p != "" {
			cleaned = append(cleaned, p)
		}
	}
	if len(cleaned) == 0 {
		return identity{}
	}

	if dir := extractChromeUserDataDir(cmdLine); dir != "" {
		lowerDir := strings.ToLower(dir)
		for _, pat := range cleaned {
			if strings.Contains(lowerDir, strings.ToLower(pat)) {
				return identity{
					App:      appPipelineChrome,
					Evidence: "流水线浏览器 · " + shortChromeDirName(dir, pat),
				}
			}
		}
	}

	args := parseWindowsCommandLine(cmdLine)
	for i, arg := range args {
		lowerArg := strings.ToLower(arg)
		if strings.HasPrefix(lowerArg, "http://") || strings.HasPrefix(lowerArg, "https://") {
			continue
		}
		for _, pat := range cleaned {
			if strings.Contains(lowerArg, strings.ToLower(pat)) {
				label := pat
				if i > 0 {
					val := arg
					if eq := strings.IndexByte(arg, '='); eq >= 0 {
						val = arg[eq+1:]
					}
					short := shortChromeDirName(val, pat)
					if short != "" && !strings.EqualFold(short, "crashpad") {
						label = short
					}
				}
				return identity{
					App:      appPipelineChrome,
					Evidence: "流水线浏览器 · " + label,
				}
			}
		}
	}
	return identity{}
}
