package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"syscall"
	"time"

	"obblog/internal/version"
	"obblog/internal/web"
)

type startOptions struct {
	PublicOrigin, AdminOrigin, OriginProxy       string
	Data, Addr, TestSource, TrustedRecoveryProxy string
	Test                                         bool
}

func main() {
	options := startOptions{}
	flag.StringVar(&options.Data, "data", "./data", "Persistent installation/configuration directory")
	flag.StringVar(&options.Addr, "addr", "127.0.0.1:8080", "HTTP listen address")
	flag.StringVar(&options.PublicOrigin, "public-origin", "", "Public reader origin (requires a separate -admin-origin host)")
	flag.StringVar(&options.AdminOrigin, "admin-origin", "", "Management and installer origin")
	flag.StringVar(&options.OriginProxy, "trusted-origin-proxy", "", "Additional proxy peer IP trusted for X-Forwarded-Proto in split-origin mode")
	flag.StringVar(&options.TrustedRecoveryProxy, "trusted-recovery-proxy", "", "Additional trusted peer IP for HTTPS password recovery behind a private reverse proxy")
	flag.StringVar(&options.TestSource, "test-source", "", "With -test, preselect a read-only import source")
	flag.BoolVar(&options.Test, "test", false, "Use a disposable test installation and remove all its data on shutdown")
	probe := flag.String("probe", "", "Probe the running server at this URL and exit; used by container health checks")
	showVersion := flag.Bool("version", false, "Print the build version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(version.String())
		return
	}
	if *probe != "" {
		if err := probeServer(*probe); err != nil {
			log.Print(err)
			os.Exit(1)
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, options); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run(parent context.Context, options startOptions) (result error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	var runtime *web.Runtime
	var err error
	var recoveryProxy netip.Addr
	if options.TrustedRecoveryProxy != "" {
		recoveryProxy, err = netip.ParseAddr(options.TrustedRecoveryProxy)
		recoveryProxy = recoveryProxy.Unmap()
		if err != nil || recoveryProxy.Zone() != "" || recoveryProxy.IsUnspecified() || recoveryProxy.IsMulticast() {
			return errors.New("-trusted-recovery-proxy 必须是一个明确的代理 IP 地址")
		}
	}
	switch {
	case options.Test:
		runtime, err = web.OpenTestRuntime(options.TestSource)
	case options.TestSource != "":
		return errors.New("-test-source 只能与 -test 一起使用")
	default:
		runtime, err = web.OpenRuntime(options.Data)
	}
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, runtime.Close()) }()
	if recoveryProxy.IsValid() {
		runtime.SetTrustedRecoveryProxy(recoveryProxy)
	}
	if err := runtime.ConfigureOrigins(options.PublicOrigin, options.AdminOrigin, options.OriginProxy); err != nil {
		return err
	}
	if options.Test {
		log.Print("测试模式")
		go func() {
			select {
			case <-runtime.Done():
				cancel()
			case <-ctx.Done():
			}
		}()
	}
	server := &http.Server{
		Addr: options.Addr, Handler: runtime.Handler(), ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, WriteTimeout: 6 * time.Minute, IdleTimeout: 60 * time.Second,
	}
	shutdownDone := make(chan struct{})
	var shutdownErr error
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			shutdownErr = errors.Join(err, server.Close())
		}
	}()
	if options.PublicOrigin != "" {
		log.Printf("OB Vault: %s/ (admin: %s/admin/; installer: %s/install)", options.PublicOrigin, options.AdminOrigin, options.AdminOrigin)
	} else {
		log.Printf("OB Vault: http://%s/ (admin: /admin/; installer: /install)", options.Addr)
	}
	serveErr := server.ListenAndServe()
	if errors.Is(serveErr, http.ErrServerClosed) {
		serveErr = nil
	}
	cancel()
	<-shutdownDone
	if serveErr != nil {
		serveErr = fmt.Errorf("serve: %w", serveErr)
	}
	return errors.Join(serveErr, shutdownErr)
}

// probeServer checks /healthz on a running instance. The shipped image has no
// HTTP client, so the binary probes itself for the container health check.
func probeServer(url string) error {
	client := &http.Client{Timeout: 4 * time.Second}
	response, err := client.Get(url)
	if err != nil {
		return fmt.Errorf("probe: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("probe: unexpected status %d", response.StatusCode)
	}
	return nil
}
