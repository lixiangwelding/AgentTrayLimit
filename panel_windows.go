package main

import (
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	wv "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

//go:embed panel.html
var panelHTML string

//go:embed assets/gauge.png
var panelIcon []byte

type command struct {
	Action string             `json:"Action"`
	Value  float64            `json:"Value,omitempty"`
	Chrome *chromePolicyPatch `json:"Chrome,omitempty"`
	Preset string             `json:"Preset,omitempty"`
}
type reply struct {
	Data  view              `json:"Data"`
	Error string            `json:"Error,omitempty"`
	Edit  string            `json:"Edit,omitempty"`
	Trim  *chromeTrimResult `json:"Trim,omitempty"`
}
type request struct {
	command
	answer chan reply
}

func runPanel() {
	reader, writer := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	var mu sync.Mutex
	send := func(c command) (reply, error) {
		mu.Lock()
		defer mu.Unlock()
		if e := writer.Encode(c); e != nil {
			return reply{}, e
		}
		var r reply
		e := reader.Decode(&r)
		return r, e
	}
	data, _ := os.UserCacheDir()
	ui := windows.NewLazySystemDLL("user32.dll")
	dpiAware := ui.NewProc("SetThreadDpiAwarenessContext")
	if dpiAware.Find() == nil {
		dpiAware.Call(^uintptr(3))
	}
	dpi, _, _ := ui.NewProc("GetDpiForSystem").Call()
	if dpi < 96 {
		dpi = 96
	}
	metrics := ui.NewProc("GetSystemMetrics")
	sw, _, _ := metrics.Call(0)
	sh, _, _ := metrics.Call(1)
	width := uint(min(1080*dpi/96, sw*94/100))
	height := uint(min(830*dpi/96, sh*90/100))
	w := wv.NewWithOptions(wv.WebViewOptions{DataPath: filepath.Join(data, "AgentTrayLimit", "WebView"), AutoFocus: true, WindowOptions: wv.WindowOptions{Title: "AgentTrayLimit · 资源面板", Width: width, Height: height, Center: true, IconId: 1}})
	if w == nil {
		os.Exit(2)
	}
	defer w.Destroy()
	var work windows.Rect
	ok, _, _ := ui.NewProc("SystemParametersInfoW").Call(0x30, 0, uintptr(unsafe.Pointer(&work)), 0)
	if ok != 0 {
		gap := int32(12 * dpi / 96)
		x := max(work.Left, work.Right-int32(width)-gap)
		y := max(work.Top, work.Bottom-int32(height)-gap)
		ui.NewProc("SetWindowPos").Call(uintptr(w.Window()), 0, uintptr(x), uintptr(y), 0, 0, 0x15)
	}
	var secret [32]byte
	rand.Read(secret[:])
	key := hex.EncodeToString(secret[:])
	e := w.Bind("control", func(token, action string, value float64) (reply, error) {
		if token != key {
			return reply{}, fmt.Errorf("unrecognized panel")
		}
		return send(command{Action: action, Value: value})
	})
	if e != nil {
		os.Exit(2)
	}
	e = w.Bind("controlChrome", func(token, action, patchJSON string) (reply, error) {
		if token != key {
			return reply{}, fmt.Errorf("unrecognized panel")
		}
		cmd := command{Action: action}
		trimmed := strings.TrimSpace(patchJSON)
		if action == "chrome-preset" {
			switch {
			case strings.HasPrefix(trimmed, "{"):
				var body struct {
					Preset string `json:"preset"`
				}
				if err := json.Unmarshal([]byte(trimmed), &body); err != nil {
					return reply{}, fmt.Errorf("无效 Chrome 预置参数: %w", err)
				}
				cmd.Preset = strings.TrimSpace(body.Preset)
			case strings.HasPrefix(trimmed, "\""):
				var s string
				if err := json.Unmarshal([]byte(trimmed), &s); err != nil {
					return reply{}, fmt.Errorf("无效 Chrome 预置参数: %w", err)
				}
				cmd.Preset = strings.TrimSpace(s)
			default:
				cmd.Preset = trimmed
			}
		} else if trimmed != "" {
			var patch chromePolicyPatch
			if err := json.Unmarshal([]byte(trimmed), &patch); err != nil {
				return reply{}, fmt.Errorf("无效 Chrome 策略参数: %w", err)
			}
			cmd.Chrome = &patch
		}
		return send(cmd)
	})
	if e != nil {
		os.Exit(2)
	}
	w.SetHtml(strings.NewReplacer("__PANEL_KEY__", key, "__ICON__", base64.StdEncoding.EncodeToString(panelIcon)).Replace(panelHTML))
	w.Run()
}

// Anonymous inherited pipes keep the panel local. Closing the window releases WebView2.
func launchPanel(events chan<- request, ended chan<- error) (*exec.Cmd, error) {
	path, e := os.Executable()
	if e != nil {
		return nil, e
	}
	cmd := exec.Command(path, "--panel-child")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: false}
	out, e := cmd.StdoutPipe()
	if e != nil {
		return nil, e
	}
	in, e := cmd.StdinPipe()
	if e != nil {
		out.Close()
		return nil, e
	}
	if e = cmd.Start(); e != nil {
		out.Close()
		in.Close()
		return nil, e
	}
	go func() {
		rd, wr := json.NewDecoder(out), json.NewEncoder(in)
		var transport error
		for {
			var c command
			if err := rd.Decode(&c); err != nil {
				if err != io.EOF {
					transport = err
				}
				break
			}
			answer := make(chan reply, 1)
			events <- request{c, answer}
			if err := wr.Encode(<-answer); err != nil {
				transport = err
				break
			}
		}
		in.Close()
		e := cmd.Wait()
		if e == nil && transport != nil {
			e = fmt.Errorf("面板通信: %w", transport)
		}
		ended <- e
	}()
	return cmd, nil
}
func focusPanel(pid int) {
	ui := windows.NewLazySystemDLL("user32.dll")
	title, _ := windows.UTF16PtrFromString("AgentTrayLimit · 资源面板")
	h, _, _ := ui.NewProc("FindWindowW").Call(0, uintptr(unsafe.Pointer(title)))
	if h == 0 {
		return
	}
	var owner uint32
	ui.NewProc("GetWindowThreadProcessId").Call(h, uintptr(unsafe.Pointer(&owner)))
	if int(owner) == pid {
		ui.NewProc("ShowWindow").Call(h, 9)
		ui.NewProc("SetForegroundWindow").Call(h)
	}
}
