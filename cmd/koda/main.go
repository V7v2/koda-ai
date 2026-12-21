package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	_ "github.com/lib/pq"
	"kodadev.in/koda/internal/agent"
	"kodadev.in/koda/internal/billing"
	"kodadev.in/koda/internal/config"
	"kodadev.in/koda/internal/mcp"
	"kodadev.in/koda/internal/provider"
	"kodadev.in/koda/internal/security"
	"kodadev.in/koda/internal/server"
	"kodadev.in/koda/internal/store"
	"kodadev.in/koda/web"
)

func main() {
	workDir, _ := os.Getwd()
	cfg := config.Load(workDir)

	hostFlag := flag.String("host", cfg.Host, "HTTP bind host")
	portFlag := flag.Int("port", cfg.Port, "HTTP bind port")
	dataDirFlag := flag.String("data-dir", cfg.DataDir, "Persistent workspace data directory")
	allowedHostsFlag := flag.String("allowed-hosts", "", "Comma-separated list of additional allowed Host header values")
	operatorTokenFlag := flag.String("operator-token", "", "Dedicated authorization token for administrative operator actions")
	simFlag := flag.Bool("enable-simulated-payments", cfg.EnableSimulatedPayments, "Enable simulated payment orders in non-production")
	mcpFlag := flag.Bool("mcp", false, "Run in Model Context Protocol (MCP 2024-11-05) stdio mode for Claude Desktop, Cursor, or Gemini CLI")
	migrateFlag := flag.Bool("migrate", false, "Apply pending PostgreSQL schema migrations and exit")
	flag.Parse()

	if *migrateFlag {
		dbURL := strings.TrimSpace(cfg.DatabaseURL)
		if dbURL == "" {
			dbURL = strings.TrimSpace(os.Getenv("POSTGRES_URL"))
		}
		if dbURL == "" {
			fmt.Fprintln(os.Stderr, "migration aborted: DATABASE_URL or POSTGRES_URL is not configured")
			os.Exit(1)
		}
		db, err := sql.Open("postgres", dbURL)
		if err != nil {
			safeErr, _ := security.RedactSecrets(err.Error())
			fmt.Fprintf(os.Stderr, "migration failed to open postgresql: %s\n", safeErr)
			os.Exit(1)
		}
		defer db.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		applied, err := billing.ApplyMigrations(ctx, db)
		if err != nil {
			safeErr, _ := security.RedactSecrets(err.Error())
			fmt.Fprintf(os.Stderr, "migration failed: %s\n", safeErr)
			os.Exit(1)
		}
		fmt.Printf("PostgreSQL migrations verified/applied successfully (%d newly applied)\n", len(applied))
		return
	}

	if *simFlag {
		if cfg.IsProduction() {
			cfg.EnableSimulatedPayments = false
		} else {
			cfg.EnableSimulatedPayments = true
		}
	}

	cfg.Host = *hostFlag
	cfg.Port = *portFlag
	cfg.DataDir = *dataDirFlag
	if *operatorTokenFlag != "" {
		cfg.OperatorToken = *operatorTokenFlag
	}
	if *allowedHostsFlag != "" {
		for _, h := range strings.Split(*allowedHostsFlag, ",") {
			if trimmed := strings.TrimSpace(h); trimmed != "" {
				cfg.AllowedHosts = append(cfg.AllowedHosts, trimmed)
			}
		}
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	if cfg.OperatorToken == "" {
		logger.Info("operator administration is unconfigured; administrative wallet top-up endpoints are disabled (set KODA_OPERATOR_TOKEN or --operator-token to enable)")
	} else {
		logger.Info("operator administration is enabled with configured authorization credential")
	}

	st, err := store.Open(cfg.DataDir)
	if err != nil {
		logger.Error("failed to initialize workspace store", "error", err)
		os.Exit(1)
	}
	defer func() {
		if err := st.Close(); err != nil {
			logger.Error("failed to release workspace store lock", "error", err)
		}
	}()

	provRegistry := provider.NewRegistry(cfg, nil)

	if *mcpFlag {
		mcpSrv := mcp.NewServer(st, provRegistry)
		if err := mcpSrv.ServeStdio(context.Background(), os.Stdin, os.Stdout); err != nil {
			logger.Error("MCP server exited with error", "error", err)
			os.Exit(1)
		}
		return
	}

	agentRuntime := agent.NewRuntime(st)

	distFS, err := web.DistFS()
	if err != nil {
		logger.Error("failed to mount embedded web assets", "error", err)
		os.Exit(1)
	}

	srv, err := server.New(cfg, st, provRegistry, agentRuntime, distFS)
	if err != nil {
		logger.Error("failed to construct HTTP server", "error", err)
		os.Exit(1)
	}
	defer func() {
		if err := srv.Close(); err != nil {
			logger.Error("failed to gracefully close server resources", "error", err)
		}
	}()

	addr := cfg.Host + ":" + strconv.Itoa(cfg.Port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		logger.Error("failed to bind HTTP listener", "error", err, "addr", addr)
		os.Exit(1)
	}
	defer ln.Close()

	tcpAddr := ln.Addr().(*net.TCPAddr)
	cfg.Port = tcpAddr.Port
	actualAddr := net.JoinHostPort(cfg.Host, strconv.Itoa(tcpAddr.Port))

	httpServer := &http.Server{
		Addr:              actualAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		// Emit machine-readable sidecar port token for Tauri desktop process discovery
		fmt.Printf("KODA_SIDECAR_PORT=%d\n", tcpAddr.Port)

		fmt.Printf("\n==============================================================\n")
		fmt.Printf("  KODA UNIFIED AI WORKSPACE // kodadev.in (v0.1.0-genesis)\n")
		fmt.Printf("  Public Website URL  : http://%s/\n", actualAddr)
		fmt.Printf("  Workspace App URL   : http://%s/app.html\n", actualAddr)
		fmt.Printf("  Persistent Store    : %s\n", cfg.DataDir)
		fmt.Printf("  OpenAI Adapter      : %s\n", statusLabel(cfg.OpenAIAPIKey != "", "OPENAI_API_KEY"))
		fmt.Printf("  Anthropic Adapter   : %s\n", statusLabel(cfg.AnthropicAPIKey != "", "ANTHROPIC_API_KEY"))
		fmt.Printf("  Gemini Adapter      : %s\n", statusLabel(cfg.GeminiAPIKey != "", "GEMINI_API_KEY"))
		fmt.Printf("  Local Sandbox       : READY (Simulated / Offline Diagnostic)\n")
		fmt.Printf("==============================================================\n\n")

		if err := httpServer.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("HTTP server exited with error", "error", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	logger.Info("shutting down Koda workspace daemon...")
	srv.SetShuttingDown()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful HTTP shutdown error", "error", err)
	}
	if err := srv.Close(); err != nil {
		logger.Error("failed to close server resources", "error", err)
	} else {
		logger.Info("Koda workspace daemon stopped cleanly")
	}
}

func statusLabel(configured bool, envVar string) string {
	if configured {
		return fmt.Sprintf("CONFIGURED (%s present)", envVar)
	}
	return fmt.Sprintf("UNCONFIGURED (set %s to enable live calls)", envVar)
}
