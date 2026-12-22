package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	updateRequest = "/var/lib/kalorihuawei/update-request" // watched by kalorihuawei-update.path
	updateResult  = "/var/lib/kalorihuawei-update/last"    // written by deploy/update.sh
)

// requestUpdate asks the root updater to run and returns its first message.
// The server itself has no right to replace its own binary.
func requestUpdate(ctx context.Context, request, result string, limit time.Duration) (string, error) {
	if _, err := os.Stat(filepath.Dir(result)); err != nil {
		return "", errors.New("the updater is not installed on this server, see deploy/install.sh")
	}
	before, _ := os.ReadFile(result)
	if err := os.WriteFile(request, nil, 0o600); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for ctx.Err() == nil {
		sleep(ctx, 200*time.Millisecond)
		// Every message starts with a precise time, so a new run always differs.
		if now, err := os.ReadFile(result); err == nil && len(now) > 0 && string(now) != string(before) {
			return strings.TrimSpace(string(now)), nil
		}
	}
	return "", errors.New("the updater did not answer in time, try again in a minute")
}
