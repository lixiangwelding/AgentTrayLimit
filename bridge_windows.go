package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
	"io"
	"net"
	"os"
	"os/exec"
	"time"
)

func pipeIdentity() (string, string, error) {
	user, e := windows.GetCurrentProcessToken().GetTokenUser()
	if e != nil {
		return "", "", e
	}
	var session uint32
	if e = windows.ProcessIdToSessionId(uint32(os.Getpid()), &session); e != nil {
		return "", "", e
	}
	sid := user.User.Sid.String()
	return fmt.Sprintf("\\\\.\\pipe\\AgentTrayLimit-v2-%s-%d", sid, session), sid, nil
}
func serveLocal(events chan<- request) (net.Listener, error) {
	path, sid, e := pipeIdentity()
	if e != nil {
		return nil, e
	}
	l, e := winio.ListenPipe(path, &winio.PipeConfig{SecurityDescriptor: "D:P(A;;GA;;;" + sid + ")"})
	if e != nil {
		return nil, e
	}
	go func() {
		for {
			c, e := l.Accept()
			if e != nil {
				return
			}
			go func() {
				defer c.Close()
				c.SetDeadline(time.Now().Add(15 * time.Second))
				var cmd command
				if json.NewDecoder(io.LimitReader(c, 16384)).Decode(&cmd) != nil {
					return
				}
				if cmd.Action == "memory" {
					cmd.Action = "memory-auto"
				}
				resp := make(chan reply, 1)
				select {
				case events <- request{cmd, resp}:
				case <-time.After(5 * time.Second):
					return
				}
				select {
				case r := <-resp:
					json.NewEncoder(c).Encode(r)
				case <-time.After(12 * time.Second):
				}
			}()
		}
	}()
	return l, nil
}
func trayCallReply(ctx context.Context, cmd command) (reply, error) {
	path, _, e := pipeIdentity()
	if e != nil {
		return reply{}, e
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	c, e := winio.DialPipeContext(ctx, path)
	if errors.Is(e, windows.ERROR_FILE_NOT_FOUND) {
		exe, x := os.Executable()
		if x != nil {
			return reply{}, x
		}
		p := exec.Command(exe)
		if x = p.Start(); x != nil {
			return reply{}, x
		}
		p.Process.Release()
		for e != nil {
			select {
			case <-ctx.Done():
				return reply{}, fmt.Errorf("托盘连接失败，请确认运行 v0.2 或更高版本: %w", e)
			case <-time.After(120 * time.Millisecond):
			}
			c, e = winio.DialPipeContext(ctx, path)
			if e != nil && !errors.Is(e, windows.ERROR_FILE_NOT_FOUND) {
				break
			}
		}
	}
	if e != nil {
		return reply{}, e
	}
	defer c.Close()
	deadline, _ := ctx.Deadline()
	c.SetDeadline(deadline)
	if e = json.NewEncoder(c).Encode(cmd); e != nil {
		return reply{}, e
	}
	var r reply
	if e = json.NewDecoder(c).Decode(&r); e != nil {
		return reply{}, e
	}
	if r.Error != "" {
		return r, errors.New(r.Error)
	}
	if r.Data.Problem != "" {
		return r, errors.New(r.Data.Problem)
	}
	return r, nil
}
func trayCall(ctx context.Context, cmd command) (view, error) {
	r, e := trayCallReply(ctx, cmd)
	return r.Data, e
}
