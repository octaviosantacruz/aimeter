// aimeterd es el daemon local de AIMeter: escanea logs locales de suscripciones
// de IA (Claude Code, Codex CLI, OpenCode, Gemini CLI), recibe snapshots de
// límites desde la extensión de navegador y expone todo por HTTP en loopback.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"aimeter/daemon/internal/api"
	"aimeter/daemon/internal/config"
	"aimeter/daemon/internal/engine"
	"aimeter/daemon/internal/registry"
	"aimeter/daemon/internal/runtime"
)

const (
	version         = "0.1.0"
	scanInterval    = 1 * time.Second
	defaultListen   = "127.0.0.1:48123"
	shutdownTimeout = 3 * time.Second
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "aimeterd:", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		listen    string
		dataDir   string
		parentPID int
		once      bool
		showVer   bool
	)
	flag.StringVar(&listen, "listen", envOr("AIMETER_LISTEN", defaultListen), "dirección de escucha (solo loopback)")
	flag.StringVar(&dataDir, "data-dir", "", "directorio de datos (default ~/Library/Application Support/AIMeter)")
	flag.IntVar(&parentPID, "parent-pid", 0, "termina el daemon si este PID desaparece")
	flag.BoolVar(&once, "once", false, "hace un scan local, imprime UsageResponse JSON y sale")
	flag.BoolVar(&showVer, "version", false, "muestra la versión y sale")
	flag.Parse()

	if showVer {
		fmt.Println("aimeterd", version)
		return nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("resolviendo HOME: %w", err)
	}
	if dataDir == "" {
		dataDir = runtime.DefaultDataDir(home)
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	cfg, cfgErr := config.Load(dataDir)
	if cfgErr != nil {
		logger.Warn("config.json inválido; usando defaults", "err", cfgErr)
	}

	eng := engine.New(engine.Options{
		Providers:    registry.New(cfg),
		DataDir:      dataDir,
		Home:         home,
		Version:      version,
		PID:          os.Getpid(),
		ScanInterval: scanInterval,
	})

	if once {
		eng.TryStartScan()
		eng.WaitScan(60 * time.Second)
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		return enc.Encode(eng.Usage())
	}

	token, err := runtime.EnsureToken(dataDir)
	if err != nil {
		return err
	}

	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return fmt.Errorf("no se pudo escuchar en %s: %w", listen, err)
	}
	host, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		_ = ln.Close()
		return err
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		_ = ln.Close()
		return err
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		_ = ln.Close()
		return fmt.Errorf("solo se permite escuchar en loopback (recibido %q)", listen)
	}

	if err := runtime.WriteInfo(dataDir, runtime.Info{
		Version:   version,
		PID:       os.Getpid(),
		Port:      port,
		StartedAt: time.Now().UTC(),
	}); err != nil {
		_ = ln.Close()
		return fmt.Errorf("escribiendo runtime.json: %w", err)
	}
	defer runtime.RemoveInfo(dataDir, os.Getpid())

	apiSrv := api.New(api.Config{
		Token:   token,
		Version: version,
		Port:    port,
		Engine:  eng,
		Logger:  logger,
	})
	httpSrv := &http.Server{
		Handler:           apiSrv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      20 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Primer scan local (asíncrono) y luego uno incremental cada 30 s.
	eng.TryStartScan()
	ticker := time.NewTicker(scanInterval)
	defer ticker.Stop()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				eng.TryStartScan()
			}
		}
	}()

	if parentPID > 0 {
		go watchParent(ctx, parentPID, stop, logger)
	}

	serveErrCh := make(chan error, 1)
	go func() { serveErrCh <- httpSrv.Serve(ln) }()
	logger.Info("aimeterd escuchando", "addr", ln.Addr().String(), "pid", os.Getpid(), "version", version, "data_dir", dataDir)

	var serveErr error
	select {
	case <-ctx.Done():
	case serveErr = <-serveErrCh:
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			stop()
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)

	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		return fmt.Errorf("servidor HTTP: %w", serveErr)
	}
	return nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// watchParent termina el daemon si el proceso padre (AIMeter.app) desaparece.
func watchParent(ctx context.Context, pid int, stop context.CancelFunc, logger *slog.Logger) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := syscall.Kill(pid, 0); err != nil && !errors.Is(err, syscall.EPERM) {
				logger.Info("proceso padre desapareció; terminando", "parent_pid", pid)
				stop()
				return
			}
		}
	}
}
