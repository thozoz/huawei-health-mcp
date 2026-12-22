package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Phone drives one Android device through the adb command line tool.
type Phone struct {
	serial    string // USB serial or ip:port
	pinFile   string
	log       *slog.Logger
	queue     chan struct{} // one tool call at a time
	results   *openResults  // search results left open for the next log_meal
	failed    []mcp.Content // the screen the running call failed on, if it has left it
	synced    time.Time     // last cloud sync seen in Huawei Health
	helper    *helper       // nil until the first use
	helperOff time.Time     // after a failure, do not try the helper before this
}

func NewPhone(serial, pinFile string, log *slog.Logger) *Phone {
	return &Phone{serial: serial, pinFile: pinFile, log: log, queue: make(chan struct{}, 1)}
}

// Acquire waits for the running call to finish and makes sure adb is connected.
func (p *Phone) Acquire(ctx context.Context) (release func(), err error) {
	select {
	case p.queue <- struct{}{}:
	case <-ctx.Done():
		return nil, errors.New("phone is busy with another call, try again")
	}
	release = func() { <-p.queue }
	if err := p.connect(ctx); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

// notSent matches adb errors where the command never reached the phone.
var notSent = regexp.MustCompile(`device '[^']*' not found|device offline`)

// adb runs one adb command. When the link is down it connects and runs it again,
// but only if the phone never got it: a tap must not happen twice.
func (p *Phone) adb(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	out, err := p.adbOnce(ctx, stdin, args...)
	if err == nil || !notSent.MatchString(err.Error()) || ctx.Err() != nil {
		return out, err
	}
	p.log.Warn("adb link lost, connecting again", "err", err)
	if e := p.connect(ctx); e != nil {
		return out, e
	}
	return p.adbOnce(ctx, stdin, args...)
}

func (p *Phone) adbOnce(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "adb", append([]string{"-s", p.serial}, args...)...)
	cmd.WaitDelay = 2 * time.Second
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return out, fmt.Errorf("adb timed out: %w", ctx.Err())
		}
		return out, fmt.Errorf("adb %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func (p *Phone) sh(ctx context.Context, cmd string) (string, error) {
	out, err := p.adb(ctx, nil, "shell", cmd)
	return strings.ReplaceAll(string(out), "\r", ""), err
}

func (p *Phone) connect(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for try := 0; ; try++ {
		out, err := p.adbOnce(ctx, nil, "get-state")
		if err == nil && strings.TrimSpace(string(out)) == "device" {
			return nil
		}
		if try == 3 || ctx.Err() != nil {
			return fmt.Errorf("phone %s is not reachable over adb: %v", p.serial, err)
		}
		if strings.Contains(p.serial, ":") {
			// A dead TCP link stays listed as "offline" until it is dropped.
			_ = exec.CommandContext(ctx, "adb", "disconnect", p.serial).Run()
			_ = exec.CommandContext(ctx, "adb", "connect", p.serial).Run()
		}
		sleep(ctx, time.Second)
	}
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
}

// Node is one labelled element on screen, in device pixels.
type Node struct {
	Text                     string
	ID                       string
	Left, Top, Right, Bottom int
}

func (n Node) X() int { return (n.Left + n.Right) / 2 }
func (n Node) Y() int { return (n.Top + n.Bottom) / 2 }

// Visible is false for web page rows scrolled away: they are clamped flat to the edge.
func (n Node) Visible() bool { return n.Right-n.Left > 4 && n.Bottom-n.Top > 4 }

type xmlNode struct {
	Text     string    `xml:"text,attr"`
	Desc     string    `xml:"content-desc,attr"`
	ID       string    `xml:"resource-id,attr"`
	Bounds   string    `xml:"bounds,attr"`
	Children []xmlNode `xml:"node"`
}

// Web pages expose inline images as their base64 or hash; those are not labels.
var imageAlt = regexp.MustCompile(`^[A-Za-z0-9+/=]{30,}$|\?hash=`)

func parseUI(data []byte) ([]Node, error) {
	start, end := bytes.Index(data, []byte("<?xml")), bytes.LastIndex(data, []byte("</hierarchy>"))
	if start < 0 || end < 0 {
		return nil, fmt.Errorf("no ui dump: %.120s", data)
	}
	var root struct {
		Nodes []xmlNode `xml:"node"`
	}
	if err := xml.Unmarshal(data[start:end+len("</hierarchy>")], &root); err != nil {
		return nil, fmt.Errorf("parse ui dump: %w", err)
	}
	var out []Node
	var walk func([]xmlNode)
	walk = func(ns []xmlNode) {
		for _, x := range ns {
			t := strings.TrimSpace(x.Text)
			if t == "" {
				t = strings.TrimSpace(x.Desc)
			}
			if t != "" && !imageAlt.MatchString(t) {
				n := Node{Text: t, ID: x.ID[strings.LastIndexByte(x.ID, '/')+1:]}
				_, _ = fmt.Sscanf(x.Bounds, "[%d,%d][%d,%d]", &n.Left, &n.Top, &n.Right, &n.Bottom)
				out = append(out, n)
			}
			walk(x.Children)
		}
	}
	walk(root.Nodes)
	return out, nil
}

func (p *Phone) rawDump(ctx context.Context) ([]byte, error) {
	var err error
	for range 4 {
		var out []byte
		out, err = p.ask(ctx, "dump")
		if errors.Is(err, errHelper) {
			out, err = p.adb(ctx, nil, "exec-out", "uiautomator dump /dev/tty")
		}
		if err == nil && bytes.Contains(out, []byte("</hierarchy>")) {
			return out, nil
		}
		if err == nil {
			err = fmt.Errorf("uiautomator: %.120s", out)
		}
		if ctx.Err() != nil {
			break
		}
		sleep(ctx, 500*time.Millisecond)
	}
	return nil, err
}

func (p *Phone) Dump(ctx context.Context) ([]Node, error) {
	raw, err := p.rawDump(ctx)
	if err != nil {
		return nil, err
	}
	return parseUI(raw)
}

func (p *Phone) Tap(ctx context.Context, x, y int) error {
	_, err := p.sh(ctx, fmt.Sprintf("input tap %d %d", x, y))
	return err
}

func (p *Phone) Swipe(ctx context.Context, x1, y1, x2, y2, ms int) error {
	_, err := p.sh(ctx, fmt.Sprintf("input swipe %d %d %d %d %d", x1, y1, x2, y2, ms))
	return err
}

var keys = map[string]string{
	"home": "HOME", "back": "BACK", "recents": "APP_SWITCH", "enter": "ENTER",
	"backspace": "DEL", "wake": "WAKEUP", "sleep": "SLEEP",
	"volume_up": "VOLUME_UP", "volume_down": "VOLUME_DOWN",
}

func (p *Phone) Key(ctx context.Context, name string) error {
	code, ok := keys[name]
	if !ok {
		return fmt.Errorf("unknown key %q", name)
	}
	_, err := p.sh(ctx, "input keyevent KEYCODE_"+code)
	return err
}

// TypeText pastes through the clipboard: `input text` cannot type ş, ğ or ı.
func (p *Phone) TypeText(ctx context.Context, text string) error {
	if _, err := p.ask(ctx, "clip "+base64.StdEncoding.EncodeToString([]byte(text))); err != nil {
		return fmt.Errorf("set clipboard: %w", err)
	}
	_, err := p.sh(ctx, "input keyevent KEYCODE_PASTE")
	return err
}

var packageName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z0-9_]+)+$`)

func (p *Phone) OpenApp(ctx context.Context, pkg string) error {
	if !packageName.MatchString(pkg) {
		return fmt.Errorf("bad package name %q", pkg)
	}
	out, err := p.sh(ctx, "monkey -p "+pkg+" -c android.intent.category.LAUNCHER 1 2>&1")
	if err != nil || !strings.Contains(out, "Events injected: 1") {
		return fmt.Errorf("could not open %s, is it installed?", pkg)
	}
	return nil
}

func (p *Phone) Screenshot(ctx context.Context) ([]byte, error) {
	return p.adb(ctx, nil, "exec-out", "screencap -p")
}

var keyguardShowing = regexp.MustCompile(`\sshowing=(true|false)`)

func (p *Phone) locked(ctx context.Context) (bool, error) {
	out, err := p.sh(ctx, "dumpsys window policy")
	if err != nil {
		return false, err
	}
	m := keyguardShowing.FindStringSubmatch(out)
	if m == nil {
		return false, errors.New("cannot read lock state")
	}
	return m[1] == "true", nil
}

var pinFormat = regexp.MustCompile(`^[0-9]{4,16}$`)

// Unlock wakes the phone and enters the PIN once. It never retries a PIN,
// because repeated wrong ones make Android lock the keypad.
func (p *Phone) Unlock(ctx context.Context) error {
	// The wake key also restarts the screen timeout when the screen is on.
	out, err := p.sh(ctx, "dumpsys power | grep -m1 mWakefulness=; input keyevent KEYCODE_WAKEUP")
	if err != nil {
		return err
	}
	if !strings.Contains(out, "Awake") {
		sleep(ctx, 700*time.Millisecond)
	}
	if locked, err := p.locked(ctx); err != nil || !locked {
		return err
	}
	b, err := os.ReadFile(p.pinFile)
	if err != nil {
		return fmt.Errorf("phone is locked and the PIN file is unreadable: %w", err)
	}
	pin := strings.TrimSpace(string(b))
	if !pinFormat.MatchString(pin) {
		return errors.New("PIN file must hold 4-16 digits")
	}
	for try := 0; ; try++ {
		if _, err := p.sh(ctx, "input keyevent KEYCODE_WAKEUP; wm dismiss-keyguard"); err != nil {
			return err
		}
		raw, err := p.rawDump(ctx)
		if err == nil && bytes.Contains(raw, []byte("pinEntry")) {
			break
		}
		if try == 10 || ctx.Err() != nil {
			return errors.New("PIN keypad did not appear, nothing typed")
		}
		sleep(ctx, time.Second)
	}
	if _, err := p.adb(ctx, []byte(pin+"\n"), "shell", `read -r p; input text "$p"`); err != nil {
		return errors.New("typing the PIN failed") // the wrapped error could echo it
	}
	for i := range 20 {
		sleep(ctx, time.Second)
		if locked, err := p.locked(ctx); err == nil && !locked {
			return nil
		}
		if i == 3 { // no auto-confirm on this PIN length
			_ = p.Key(ctx, "enter")
		}
	}
	return errors.New("still locked after entering the PIN once, not retrying")
}
