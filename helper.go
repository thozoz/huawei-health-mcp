package main

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
)

//go:embed helper/helper.dex
var helperDex []byte

const helperPath = "/data/local/tmp/kh-helper.dex"

// helper is the Java process on the phone, see helper/Helper.java.
type helper struct {
	cmd   *exec.Cmd
	in    io.WriteCloser
	lines chan string // closed when the process ends
}

func (p *Phone) startHelper(ctx context.Context) (*helper, error) {
	// umask: this file is run, and the dump holds the screen, so other apps get neither.
	// rm: a copy written while adb ran as root cannot be overwritten later.
	// base64: adb on Windows reads stdin as text and stops at a 0x1A byte.
	if _, err := p.adb(ctx, []byte(base64.StdEncoding.EncodeToString(helperDex)), "shell", "umask 077; rm -f "+helperPath+"; base64 -d > "+helperPath); err != nil {
		return nil, err
	}
	// Not tied to ctx: it outlives this call.
	cmd := exec.Command("adb", "-s", p.serial, "shell",
		"umask 077; CLASSPATH="+helperPath+":/system/framework/uiautomator.jar exec app_process /system/bin Helper")
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	h := &helper{cmd: cmd, in: in, lines: make(chan string, 1)}
	go func() {
		defer close(h.lines)
		r := bufio.NewReader(out)
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				break
			}
			h.lines <- strings.TrimSpace(line)
		}
		_ = cmd.Wait()
	}()
	return h, nil
}

func (p *Phone) stopHelper() {
	if h := p.helper; h != nil {
		p.helper = nil
		_ = h.in.Close()
		_ = h.cmd.Process.Kill()
		go func() { // let the reader finish
			for range h.lines {
			}
		}()
	}
}

var errHelper = errors.New("the helper on the phone does not answer")

// ask sends one request to the helper, starting it when needed. errHelper
// means the helper itself is broken; other errors are its answer.
func (p *Phone) ask(ctx context.Context, request string) ([]byte, error) {
	if time.Now().Before(p.helperOff) {
		return nil, errHelper
	}
	var why error
	for range 2 {
		if p.helper == nil {
			h, err := p.startHelper(ctx)
			if err != nil {
				why = err
				continue
			}
			p.helper = h
		}
		if _, err := io.WriteString(p.helper.in, request+"\n"); err != nil {
			why = err
			p.stopHelper()
			continue
		}
		select {
		case line, open := <-p.helper.lines:
			if data, ok := strings.CutPrefix(line, "ok"); open && ok {
				return base64.StdEncoding.DecodeString(strings.TrimSpace(data))
			}
			if msg, ok := strings.CutPrefix(line, "err "); open && ok {
				return nil, errors.New(msg)
			}
			why = fmt.Errorf("unexpected answer %.120q", line)
		case <-time.After(12 * time.Second):
			why = errors.New("no answer in 12s")
		case <-ctx.Done():
			p.stopHelper() // its late answer must not be read by the next call
			return nil, ctx.Err()
		}
		p.stopHelper()
	}
	if ctx.Err() == nil {
		p.log.Warn("helper failed, using the slow way for 5 minutes", "err", why)
		p.helperOff = time.Now().Add(5 * time.Minute)
	}
	return nil, errHelper
}
