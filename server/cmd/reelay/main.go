package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/reelay/server/internal/api"
	"github.com/reelay/server/internal/audit"
	"github.com/reelay/server/internal/auth"
	"github.com/reelay/server/internal/config"
	"github.com/reelay/server/internal/db"
	"github.com/reelay/server/internal/scrypto"
	"github.com/reelay/server/internal/thumbs"
)

const version = "0.1.0"

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	cmd := os.Args[1]
	args := os.Args[2:]
	var err error

	switch cmd {
	case "serve":
		err = runServe(args)
	case "bootstrap-admin":
		err = runBootstrapAdmin(args)
	case "issue-qr":
		err = runIssueQR(args)
	case "backup":
		err = runBackup(args)
	case "version":
		fmt.Println("reelay", version)
	case "-h", "--help", "help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", cmd)
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Println(`Reelay self-hosted gallery backup server

Usage:
  reelay serve [flags]            Start HTTPS-fronted API server (loopback only by default)
  reelay bootstrap-admin [flags]  Create initial admin account securely (no default password)
  reelay issue-qr [flags]         Issue a single-use onboarding QR payload for an existing user
  reelay backup [flags]           Create an online SQLite backup via VACUUM INTO
  reelay version                  Print server version`)
}

func runServe(args []string) error {
	cfg, err := config.LoadFromEnv()
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.StringVar(&cfg.ListenAddr, "listen", cfg.ListenAddr, "Bind address (default 127.0.0.1:8080)")
	fs.BoolVar(&cfg.AllowNonLoopback, "allow-non-loopback", cfg.AllowNonLoopback, "Explicitly permit binding outside loopback")
	fs.StringVar(&cfg.PublicBaseURL, "public-url", cfg.PublicBaseURL, "Public HTTPS base URL embedded in QR codes")
	fs.StringVar(&cfg.DBPath, "db", cfg.DBPath, "Path to SQLite database file")
	fs.BoolVar(&cfg.InsecureCookies, "insecure-cookies", cfg.InsecureCookies, "Allow HTTP cookies for local dev only")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := cfg.Validate(); err != nil {
		return err
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	database, err := db.Open(cfg.DBPath)
	if err != nil {
		return err
	}
	defer database.Close()

	authSvc := auth.NewService(database, cfg)
	thumbGen := thumbs.New(database, cfg.ThumbWorkers, cfg.MaxThumbDim)
	thumbGen.Start()
	defer thumbGen.Stop()

	srv := api.NewServer(cfg, database, authSvc, thumbGen)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Run cleanup once on startup, then periodically.
	srv.CleanupExpired(ctx)
	srv.StartCleanupLoop(ctx)

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       5 * time.Minute,  // allows slow uplink chunks up to 25 MiB
		WriteTimeout:      10 * time.Minute, // allows Range video streaming
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    1 << 16,
	}

	go func() {
		<-ctx.Done()
		slog.Info("shutting down gracefully")
		shCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shCtx)
	}()

	slog.Info("reelay server listening", "addr", cfg.ListenAddr, "max_chunk_mb", cfg.MaxChunkSize/(1024*1024))
	if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func runBootstrapAdmin(args []string) error {
	cfg, err := config.LoadFromEnv()
	if err != nil {
		// Allow running bootstrap even if non-relevant env unset
		cfg = config.Default()
	}
	fs := flag.NewFlagSet("bootstrap-admin", flag.ContinueOnError)
	email := fs.String("email", "", "Admin email address (optional if QR-only)")
	displayName := fs.String("display-name", "Admin", "Admin display name")
	passwordStdin := fs.Bool("password-stdin", false, "Read fallback password from stdin (no echo/CLI args)")
	issueQR := fs.Bool("qr", false, "Print a one-time onboarding QR JSON payload for the created admin")
	publicURL := fs.String("public-url", cfg.PublicBaseURL, "Public HTTPS base URL for QR payload")
	dbPath := fs.String("db", cfg.DBPath, "Path to SQLite database file")
	if err := fs.Parse(args); err != nil {
		return err
	}

	database, err := db.Open(*dbPath)
	if err != nil {
		return err
	}
	defer database.Close()

	var existingAdmins int
	if err := database.SQL.QueryRow("SELECT COUNT(1) FROM users WHERE role = 'admin'").Scan(&existingAdmins); err != nil {
		return err
	}
	if existingAdmins > 0 {
		return errors.New("an admin account already exists; use the Admin API/UI or 'issue-qr'")
	}

	var pwHashArg any
	pwEnabled := 0
	cleanEmail := strings.ToLower(strings.TrimSpace(*email))
	if *passwordStdin {
		if cleanEmail == "" {
			return errors.New("--email is required when using --password-stdin")
		}
		reader := bufio.NewReader(os.Stdin)
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("read password from stdin: %w", err)
		}
		password := strings.TrimRight(line, "\r\n")
		if len(password) < 10 {
			return errors.New("password must be at least 10 characters")
		}
		h, err := scrypto.HashPassword(password, scrypto.ArgonParams{
			MemoryKiB: cfg.ArgonMemoryKiB,
			Time:      cfg.ArgonTime,
			Threads:   cfg.ArgonThreads,
		})
		if err != nil {
			return err
		}
		pwHashArg = h
		pwEnabled = 1
	} else if !*issueQR {
		return errors.New("specify --password-stdin and/or --qr to bootstrap initial admin without hardcoded defaults")
	}

	var emailArg any
	if cleanEmail != "" {
		emailArg = cleanEmail
	}
	userID := scrypto.NewUUID()
	nowStr := db.NowUTC()
	ctx := context.Background()

	if _, err := database.SQL.ExecContext(ctx, `
INSERT INTO users (id, email, display_name, role, password_hash, password_login_enabled, status, created_at, updated_at)
VALUES (?, ?, ?, 'admin', ?, ?, 'active', ?, ?)`,
		userID, emailArg, strings.TrimSpace(*displayName), pwHashArg, pwEnabled, nowStr, nowStr,
	); err != nil {
		return err
	}
	_ = audit.Log(ctx, database.SQL, audit.Event{
		ActorUserID: userID,
		Action:      "admin_bootstrapped",
		TargetType:  "user",
		TargetID:    userID,
		Details:     map[string]any{"password_login_enabled": pwEnabled == 1},
		IPAddress:   "cli",
	})

	fmt.Printf("Created admin user %s (%s)\n", strings.TrimSpace(*displayName), userID)
	if *issueQR {
		authSvc := auth.NewService(database, cfg)
		tokenID, rawToken, exp, err := authSvc.CreateInviteQRToken(ctx, userID, userID, cfg.QRTokenTTL, "cli", "reelay-cli")
		if err != nil {
			return err
		}
		payload, _ := json.Marshal(map[string]any{
			"v":      1,
			"server": strings.TrimRight(*publicURL, "/"),
			"token":  rawToken,
		})
		fmt.Printf("One-time QR token ID: %s\nExpires: %s\nPayload: %s\n", tokenID, exp, string(payload))
	}
	return nil
}

func runIssueQR(args []string) error {
	cfg, err := config.LoadFromEnv()
	if err != nil {
		cfg = config.Default()
	}
	fs := flag.NewFlagSet("issue-qr", flag.ContinueOnError)
	email := fs.String("email", "", "Target user email")
	userIDFlag := fs.String("user-id", "", "Target user UUID")
	publicURL := fs.String("public-url", cfg.PublicBaseURL, "Public HTTPS base URL for QR payload")
	ttlSec := fs.Int("ttl", int(cfg.QRTokenTTL.Seconds()), "TTL in seconds (60..3600)")
	dbPath := fs.String("db", cfg.DBPath, "Path to SQLite database file")
	if err := fs.Parse(args); err != nil {
		return err
	}

	database, err := db.Open(*dbPath)
	if err != nil {
		return err
	}
	defer database.Close()

	targetID := strings.TrimSpace(*userIDFlag)
	if targetID == "" {
		cleanEmail := strings.ToLower(strings.TrimSpace(*email))
		if cleanEmail == "" {
			return errors.New("provide --email or --user-id")
		}
		if err := database.SQL.QueryRow("SELECT id FROM users WHERE email = ?", cleanEmail).Scan(&targetID); err != nil {
			return fmt.Errorf("lookup user: %w", err)
		}
	}

	authSvc := auth.NewService(database, cfg)
	tokenID, rawToken, exp, err := authSvc.CreateInviteQRToken(
		context.Background(), targetID, "", time.Duration(*ttlSec)*time.Second, "cli", "reelay-cli",
	)
	if err != nil {
		return err
	}
	payload, _ := json.Marshal(map[string]any{
		"v":      1,
		"server": strings.TrimRight(*publicURL, "/"),
		"token":  rawToken,
	})
	fmt.Printf("One-time QR token ID: %s\nExpires: %s\nPayload: %s\n", tokenID, exp, string(payload))
	return nil
}

func runBackup(args []string) error {
	cfg := config.Default()
	if envCfg, err := config.LoadFromEnv(); err == nil {
		cfg = envCfg
	}
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	dbPath := fs.String("db", cfg.DBPath, "Path to SQLite database file")
	outPath := fs.String("out", "", "Destination SQLite backup file path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*outPath) == "" {
		return errors.New("--out destination path is required")
	}
	database, err := db.Open(*dbPath)
	if err != nil {
		return err
	}
	defer database.Close()
	if err := database.Backup(context.Background(), *outPath); err != nil {
		return err
	}
	fmt.Printf("Backup written to %s\n", *outPath)
	return nil
}
