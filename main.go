// Command kalorihuawei is an MCP server that drives an Android phone over adb,
// with ready-made flows for logging meals in Huawei Health.
package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// serveSite serves the files of an optional public page.
func serveSite(dir string) http.Handler {
	files := http.FileServer(http.Dir(dir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "public, max-age=300")
		files.ServeHTTP(w, r)
	})
}

var version = "dev" // set at build time

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "kalorihuawei:", err)
		os.Exit(1)
	}
}

func run() error {
	home, _ := os.UserHomeDir()
	addr := flag.String("addr", "127.0.0.1:8080", "listen address")
	serial := flag.String("serial", "", "adb serial, or ip:port for Wi-Fi")
	pinFile := flag.String("pin-file", filepath.Join(home, ".kalorihuawei-pin"), "file holding the phone's PIN")
	tokenFile := flag.String("token-file", filepath.Join(home, ".kalorihuawei-token"), "file holding the bearer token")
	ntfy := flag.String("ntfy", os.Getenv("NTFY_URL"), "ntfy topic URL to alert when the phone goes offline")
	site := flag.String("site", os.Getenv("SITE_DIR"), "folder with a public web page to serve at /")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return nil
	}
	if *serial == "" {
		return errors.New("-serial is required")
	}
	b, err := os.ReadFile(*tokenFile)
	if err != nil {
		return fmt.Errorf("token file: %w", err)
	}
	token := strings.TrimSpace(string(b))
	if len(token) < 32 {
		return errors.New("the token must be at least 32 characters")
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	phone := NewPhone(*serial, *pinFile, log)
	go watch(ctx, phone, *ntfy, time.Minute)
	srv := newServer(phone)
	mux := http.NewServeMux()
	if *site != "" {
		mux.Handle("/", serveSite(*site))
	}
	mux.Handle("/mcp", bearer(token, mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{Stateless: true})))
	hs := &http.Server{Addr: *addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	drained := make(chan struct{})
	go func() {
		<-ctx.Done()
		// Let a running call finish: stopping halfway could leave a meal half saved.
		c, cancel := context.WithTimeout(context.Background(), callLimit+10*time.Second)
		defer cancel()
		_ = hs.Shutdown(c)
		close(drained)
	}()
	log.Info("listening", "addr", *addr, "serial", *serial)
	if err := hs.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-drained
	return nil
}

func bearer(token string, next http.Handler) http.Handler {
	want := sha256.Sum256([]byte(token))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		sum := sha256.Sum256([]byte(got))
		if !ok || subtle.ConstantTimeCompare(sum[:], want[:]) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// watch sends one alert when the phone has been unreachable for three checks
// in a row, and one when it is back.
func watch(ctx context.Context, p *Phone, ntfy string, every time.Duration) {
	fails := 0
	for {
		sleep(ctx, every)
		if ctx.Err() != nil {
			return
		}
		c, cancel := context.WithTimeout(ctx, 2*time.Minute)
		release, err := p.Acquire(c)
		if err == nil {
			release()
		}
		cancel()
		switch {
		case err != nil:
			fails++
			p.log.Warn("phone check failed", "fails", fails, "err", err)
			if fails == 3 {
				notify(ctx, p, ntfy, "Phone is unreachable")
			}
		case fails >= 3:
			notify(ctx, p, ntfy, "Phone is back")
			fails = 0
		default:
			fails = 0
		}
	}
}

func notify(ctx context.Context, p *Phone, url, msg string) {
	if url == "" {
		return
	}
	c, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(c, http.MethodPost, url, strings.NewReader(msg))
	if err == nil {
		if token := os.Getenv("NTFY_TOKEN"); token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		var resp *http.Response
		if resp, err = http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				err = errors.New(resp.Status)
			}
		}
	}
	if err != nil {
		p.log.Error("ntfy failed", "err", err)
	}
}
