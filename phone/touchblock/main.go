//go:build linux

// touchblock holds an exclusive grab on the touchscreen so Android never sees
// its events. The kernel drops the grab when this process exits, so killing it
// or rebooting always brings touch back.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const eviocgrab = 0x40044590 // _IOW('E', 0x90, int)

func findDevice(name string) (string, error) {
	paths, _ := filepath.Glob("/sys/class/input/event*/device/name")
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err == nil && strings.TrimSpace(string(b)) == name {
			return "/dev/input/" + strings.Split(p, "/")[4], nil
		}
	}
	return "", fmt.Errorf("input device %q not found", name)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "touchblock:", err)
	os.Exit(1)
}

func main() {
	name := flag.String("name", "sec_touchscreen", "input device name")
	limit := flag.Duration("for", 0, "release after this long (0 = until killed)")
	flag.Parse()

	dev, err := findDevice(*name)
	if err != nil {
		fail(err)
	}
	fd, err := syscall.Open(dev, syscall.O_RDONLY, 0)
	if err != nil {
		fail(err)
	}
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), eviocgrab, 1); e != 0 {
		fail(fmt.Errorf("grab %s: %w", dev, e))
	}
	fmt.Println("grabbed", dev)

	if *limit > 0 {
		time.AfterFunc(*limit, func() { os.Exit(0) })
	}
	buf := make([]byte, 4096)
	for {
		if _, err := syscall.Read(fd, buf); err != nil && err != syscall.EINTR {
			fail(err)
		}
	}
}
