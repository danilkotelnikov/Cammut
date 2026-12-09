// Command cammut-upstreams serves loopback-only, bearer-authenticated Streamable HTTP MCP endpoints
// for arc-crawler (127.0.0.1:8766/mcp) and arxloit (127.0.0.1:8767/mcp).
package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"cammut/internal/arxloit"
	"cammut/internal/crawler"
)

func checkLoopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid listen address %q: %w", addr, err)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("listen address %q must be a literal loopback IP (127.0.0.1 or ::1)", addr)
	}
	return nil
}

func bearerGuard(expected string, build func() *mcp.Server) (http.Handler, error) {
	if len(expected) < 24 {
		return nil, errors.New("upstream bearer key must be at least 24 characters")
	}
	stream := mcp.NewStreamableHTTPHandler(func(_ *http.Request) *mcp.Server {
		return build()
	}, &mcp.StreamableHTTPOptions{
		Stateless:                  true,
		JSONResponse:               true,
		DisableLocalhostProtection: true,
	})

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		auth := r.Header.Get("Authorization")
		const pref = "Bearer "
		if !strings.HasPrefix(auth, pref) {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		got := auth[len(pref):]
		if len(got) != len(expected) || subtle.ConstantTimeCompare([]byte(got), []byte(expected)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodPost {
			r.Header.Set("Accept", "application/json, text/event-stream")
		}
		stream.ServeHTTP(w, r)
	})
	return mux, nil
}

func main() {
	crawlerAddr := flag.String("crawler-listen", "127.0.0.1:8766", "loopback listen address for arc-crawler MCP")
	arxloitAddr := flag.String("arxloit-listen", "127.0.0.1:8767", "loopback listen address for arxloit MCP")
	pythonPath := flag.String("python", "", "Python interpreter for crawler_engine.py (auto-detected when omitted)")
	engineScript := flag.String("engine", "", "path to crawler_engine.py (uses embedded engine when omitted or absent)")
	downloadRoot := flag.String("download-root", "/var/lib/cammut-data/downloads", "confined root for web_download and bioart_entry")
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	for _, a := range []string{*crawlerAddr, *arxloitAddr} {
		if err := checkLoopback(a); err != nil {
			log.Error("invalid listen address", "err", err.Error())
			os.Exit(2)
		}
	}

	arxSvc, err := arxloit.Default()
	if err != nil {
		log.Error("load arxloit datasets", "err", err.Error())
		os.Exit(1)
	}
	crawlRunner, err := crawler.NewRunner(crawler.Options{
		PythonPath:    *pythonPath,
		EngineScript:  *engineScript,
		DownloadRoot:  *downloadRoot,
		MaxConcurrent: 4,
	})
	if err != nil {
		log.Error("init crawler runner", "err", err.Error())
		os.Exit(1)
	}

	crawlHandler, err := bearerGuard(strings.TrimSpace(os.Getenv("ARC_CRAWLER_UPSTREAM_KEY")), func() *mcp.Server {
		return crawler.NewMCPServer(crawlRunner)
	})
	if err != nil {
		log.Error("arc-crawler auth setup", "err", err.Error())
		os.Exit(2)
	}
	arxHandler, err := bearerGuard(strings.TrimSpace(os.Getenv("ARXLOIT_UPSTREAM_KEY")), func() *mcp.Server {
		return arxloit.NewMCPServer(arxSvc)
	})
	if err != nil {
		log.Error("arxloit auth setup", "err", err.Error())
		os.Exit(2)
	}

	s1 := &http.Server{Addr: *crawlerAddr, Handler: crawlHandler, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 60 * time.Second, WriteTimeout: 300 * time.Second}
	s2 := &http.Server{Addr: *arxloitAddr, Handler: arxHandler, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 60 * time.Second}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errc := make(chan error, 2)
	go func() {
		log.Info("arc-crawler MCP listening", "addr", *crawlerAddr)
		errc <- s1.ListenAndServe()
	}()
	go func() {
		log.Info("arxloit MCP listening", "addr", *arxloitAddr)
		errc <- s2.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Error("server exited", "err", err.Error())
		}
	}
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = s1.Shutdown(sctx)
	_ = s2.Shutdown(sctx)
}
