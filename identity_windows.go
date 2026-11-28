package main

import (
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
	"strings"
	"unsafe"
)

type identity struct{ App, Evidence string }

var familyName = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetPackageFamilyName")

func candidate(name string) bool {
	switch strings.ToLower(name) {
	case "chatgpt.exe", "codex.exe", "claude.exe", "antigravity.exe", "agy.exe", "language_server.exe", "codex-code-mode-host.exe", "codex-computer-use-swift.exe":
		return true
	}
	return false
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
