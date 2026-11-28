package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestObservedWindowsIdentities(t *testing.T) {
	for _, tc := range []struct{ exe, path, family, want string }{
		{"ChatGPT.exe", "", "OpenAI.Codex_2p2nqsd0c76g0", "Codex"},
		{"ChatGPT.exe", "", "OpenAI.ChatGPT-Desktop_2p2nqsd0c76g0", "ChatGPT"},
		{"claude.exe", "", "Claude_pzs8sxrjxfjjc", "Claude"},
		{"ChatGPT.exe", "C:/Games/ChatGPT.exe", "", ""},
		{"claude.exe", "C:/Games/claude.exe", "Unknown_publisher", ""},
		{"Antigravity.exe", filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Antigravity", "Antigravity.exe"), "", "Antigravity"},
	} {
		if got := rootIdentity(tc.exe, tc.path, tc.family).App; got != tc.want {
			t.Errorf("%s/%s: got %q want %q", tc.exe, tc.family, got, tc.want)
		}
	}
}
func TestLiveGroupSamplingReadOnly(t *testing.T) {
	var m monitor
	m.sample(nil)
	time.Sleep(time.Millisecond * 150)
	m.sample(nil)
	if m.Problem != "" || len(m.History) != 2 || !m.History[1].ValidCPU {
		t.Fatal("sampling", m.Problem)
	}
	for _, g := range m.Groups {
		if g.Managed != 0 {
			t.Fatal("normal mode must be read-only")
		}
		t.Logf("%s: %d processes, %.2f GiB", g.Name, len(g.Processes), g.GiB)
	}
}
