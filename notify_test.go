package main

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNotify(t *testing.T) {
	var auth string
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		w.WriteHeader(status)
	}))
	defer srv.Close()
	t.Setenv("NTFY_TOKEN", "secret")
	var logs bytes.Buffer
	p := NewPhone("x", "", slog.New(slog.NewTextHandler(&logs, nil)))

	notify(context.Background(), p, srv.URL, "hi")
	if auth != "Bearer secret" || logs.Len() != 0 {
		t.Fatalf("auth %q, logs %q", auth, logs.String())
	}
	status = http.StatusForbidden
	notify(context.Background(), p, srv.URL, "hi")
	if !strings.Contains(logs.String(), "403") || strings.Contains(logs.String(), "secret") {
		t.Fatalf("a refused message must be logged without the token: %q", logs.String())
	}
}
