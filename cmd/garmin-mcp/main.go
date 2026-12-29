package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/momzbrams/garmin-mcp/internal/garmin"
	"github.com/momzbrams/garmin-mcp/internal/mcpserver"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		// Only fixed messages are returned by run; never print configuration.
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("garmin-mcp", flag.ContinueOnError)
	flags.SetOutput(io.Discard) // Invalid arguments may contain private values.
	transport := flags.String("transport", "stdio", "stdio or http (local only)")
	listen := flags.String("listen", "127.0.0.1:8080", "HTTP loopback IP and port")
	parseErr := flags.Parse(args)
	if errors.Is(parseErr, flag.ErrHelp) {
		flags.SetOutput(os.Stderr)
		flags.PrintDefaults()
		return nil
	}
	if parseErr != nil || flags.NArg() != 0 {
		return errors.New("invalid command arguments")
	}
	if *transport != "stdio" && *transport != "http" {
		return errors.New("transport must be stdio or http")
	}
	if *transport == "http" && !loopbackAddress(*listen) {
		return errors.New("HTTP requires a literal loopback IP and port until remote authentication is implemented")
	}
	client, err := garmin.NewClient(garmin.Config{
		APIKey:   os.Getenv("GARMIN_API_KEY"),
		Region:   os.Getenv("GARMIN_REGION"),
		CacheDir: os.Getenv("GARMIN_CACHE_DIR"),
	})
	if err != nil {
		return errors.New("invalid private Garmin configuration or unavailable cache")
	}
	defer client.Close()
	server := mcpserver.New(client)
	if *transport == "stdio" {
		if err := server.Run(ctx, &mcp.StdioTransport{}); err != nil && ctx.Err() == nil {
			return errors.New("MCP STDIO server failed")
		}
		return nil
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", mcpserver.LocalHTTPHandler(server))
	listener, err := net.Listen("tcp", *listen)
	if err != nil {
		return errors.New("HTTP listener unavailable")
	}
	httpServer := &http.Server{
		Handler: mux, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, WriteTimeout: 100 * time.Second,
		IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if httpServer.Shutdown(shutdownCtx) != nil {
				httpServer.Close()
			}
		case <-done:
		}
	}()
	if err := httpServer.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return errors.New("MCP HTTP server failed")
	}
	return nil
}

func loopbackAddress(value string) bool {
	addr, err := netip.ParseAddrPort(value)
	return err == nil && addr.Addr().IsLoopback()
}
