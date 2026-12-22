package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRequestUpdate(t *testing.T) {
	dir := t.TempDir()
	request, result := filepath.Join(dir, "request"), filepath.Join(dir, "last")
	if err := os.WriteFile(result, []byte("old message\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := requestUpdate(context.Background(), request, result, 300*time.Millisecond); err == nil {
		t.Fatal("an old message was taken as the answer")
	}
	go func() {
		time.Sleep(300 * time.Millisecond)
		_ = os.WriteFile(result, []byte("new message\n"), 0o600)
	}()
	got, err := requestUpdate(context.Background(), request, result, 5*time.Second)
	if err != nil || got != "new message" {
		t.Fatalf("got %q, %v", got, err)
	}
}
