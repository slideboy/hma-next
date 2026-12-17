package main

import (
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"hma-next/internal/manager"
	"hma-next/internal/storage"
)

// buildVersion is injected by the release pipeline. "dev" means an unstamped build.
var buildVersion = "dev"

func main() {
	if err := run(os.Args[1:]); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 && args[0] == "serve" {
		return runManagerWithSignals(
			func(ctx context.Context, stop context.CancelFunc) error {
				err := runCommand(ctx, stop, args)
				if errors.Is(err, errRestoreStartup) && ctx.Err() == nil {
					log.Printf("HMA Next: retrying with previous data: %v", err)
					return runCommand(ctx, stop, args)
				}
				return err
			},
		)
	}

	return runCommand(context.Background(), func() {}, args)
}

func runCommand(
	ctx context.Context,
	stop context.CancelFunc,
	args []string,
) (result error) {
	if len(args) < 1 {
		return errors.New("usage: hma-manager version|init-admin|reset-admin|backup|backup-full|restore-full|serve [options]")
	}

	// Private files, including SQLite journals, must not be world-readable.
	unix.Umask(0077)

	switch args[0] {
	case "version":
		if len(args) != 1 {
			return errors.New("usage: hma-manager version")
		}
		fmt.Fprintln(os.Stdout, buildVersion)
		return nil

	case "init-admin":
		flags := flag.NewFlagSet("init-admin", flag.ContinueOnError)
		dbPath := flags.String("db", "./data/hma.db", "SQLite database path")
		username := flags.String("user", "admin", "initial administrator username")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}

		// Schema initialization belongs to serve, after any required
		// pre-migration backup.
		if err := requireInitializedManager(
			context.Background(),
			*dbPath,
			buildVersion,
		); err != nil {
			return err
		}

		tty, err := openInitAdminTTY()
		if err != nil {
			return err
		}
		defer tty.Close()
		return runInitAdminCommand(context.Background(), os.Stdout, *dbPath, *username, tty.ReadPassword)

	case "reset-admin":
		flags := flag.NewFlagSet("reset-admin", flag.ContinueOnError)
		dbPath := flags.String("db", "./data/hma.db", "existing SQLite database path")
		username := flags.String("user", "admin", "existing administrator username")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		tty, err := openInitAdminTTY()
		if err != nil {
			return err
		}
		defer tty.Close()
		return runResetAdminCommand(context.Background(), os.Stdout, *dbPath, *username, tty.ReadPassword)

	case "backup":
		flags := flag.NewFlagSet("backup", flag.ContinueOnError)
		dbPath := flags.String("db", "./data/hma.db", "existing SQLite database path")
		outputPath := flags.String("out", "", "new backup SQLite file path")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if err := storage.BackupSQLite(context.Background(), *dbPath, *outputPath); err != nil {
			return err
		}
		fmt.Fprintln(os.Stdout, "SQLite backup created and integrity verified.")
		return nil

	case "backup-full":
		flags := flag.NewFlagSet("backup-full", flag.ContinueOnError)
		dbPath := flags.String("db", "./data/hma.db", "existing SQLite database path")
		tlsDir := flags.String("tls-dir", "", "directory containing persistent local TLS identity")
		outputPath := flags.String("out", "", "new private .tar.gz archive")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if err := runFullBackup(context.Background(), *dbPath, *tlsDir, *outputPath); err != nil {
			return err
		}
		fmt.Fprintln(os.Stdout, "Full backup created (SQLite + TLS).")
		return nil

	case "restore-full":
		flags := flag.NewFlagSet("restore-full", flag.ContinueOnError)
		archive := flags.String("in", "", "existing E10-A backup archive")
		dataDir := flags.String("data-dir", "", "existing empty data directory")
		tlsDir := flags.String("tls-dir", "", "existing empty TLS directory")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if err := runFullRestore(context.Background(), *archive, *dataDir, *tlsDir); err != nil {
			return err
		}
		fmt.Fprintln(os.Stdout, "Full restore completed (SQLite + TLS).")
		return nil

	case "serve":
		flags := flag.NewFlagSet("serve", flag.ContinueOnError)
		dbPath := flags.String("db", "./data/hma.db", "SQLite database path")
		listen := flags.String("listen", "127.0.0.1:8443", "HTTPS listen address")
		cert := flags.String("tls-cert", "", "TLS certificate PEM path")
		key := flags.String("tls-key", "", "TLS private key PEM path")
		frontend := flags.String("frontend", "../frontend/dist", "compiled Vue frontend directory")
		tlsHost := flags.String("tls-host", "", "optional IPv4, IPv6 or DNS name for first local TLS certificate")
		backupDir := flags.String("backup-dir", "/backup", "persistent automatic backup directory")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if *cert == "" || *key == "" {
			return errors.New("TLS certificate and private key are required")
		}
		if strings.TrimSpace(*listen) == "" {
			return errors.New("HTTPS listen address is required")
		}

		if err := ctx.Err(); err != nil {
			return err
		}

		if _, err := manager.BackupLocation(); err != nil {
			return err
		}

		restoring, restoreContinuity, err := prepareRestoreStartup(
			ctx, *dbPath, *cert, *key, *backupDir, *tlsHost, buildVersion,
		)
		if err != nil {
			return err
		}

		retryRestore := true

		// Runs after the database close defer.
		defer func() {
			if restoring && result != nil && retryRestore &&
				ctx.Err() == nil {
				result = errors.Join(errRestoreStartup, result)
			}
		}()

		db, serverCert, serverKey, err := initializeManagerForServe(
			ctx,
			*dbPath,
			*cert,
			*key,
			*tlsHost,
			*backupDir,
			buildVersion,
		)
		if err != nil {
			return err
		}
		defer func() {
			if err := db.Close(); err != nil {
				retryRestore = false
				result = errors.Join(
					result,
					fmt.Errorf("close Manager SQLite database: %w", err),
				)
			}
		}()

		auth, err := manager.NewAdminAuthService(
			storage.NewAdminUserStore(db),
			storage.NewAdminSessionStore(db),
		)
		if err != nil {
			return err
		}

		fileInfo, err := os.Stat(filepath.Join(*frontend, "index.html"))
		if err != nil || !fileInfo.Mode().IsRegular() {
			return errors.New("compiled frontend/index.html is required")
		}

		tlsIdentity, err := tls.LoadX509KeyPair(serverCert, serverKey)
		if err != nil {
			return fmt.Errorf("load public TLS identity: %w", err)
		}

		managerFingerprint := manager.ReadManagerBootFingerprint()

		if err := storage.ReconcileManagerHost(
			ctx, db, managerFingerprint,
		); err != nil {
			return fmt.Errorf("initialize Manager host detection: %w", err)
		}

		backup := newRuntimeBackupCoordinator(
			ctx,
			*dbPath,
			*cert,
			*key,
			*backupDir,
		)

		api := manager.RoutesWithAgentPackage(auth, log.Default(), db,
			"/opt/hma-agent/agent-linux-amd64.tar.gz",
			tlsIdentity.Certificate[0], managerFingerprint)

		api = routesWithRuntimeBackup(
			auth, log.Default(), api, backup,
		)

		api = routesWithRuntimeRestore(
			auth, log.Default(), api, backup, stop,
			*cert, *key, *tlsHost, buildVersion,
		)

		setup := adminSetupHTTP{db: db}
		versionHandler := newVersionHandler(buildVersion)
		files := http.FileServer(http.Dir(*frontend))
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
			if r.URL.Path == "/api/v1/version" {
				versionHandler.ServeHTTP(w, r)
				return
			}
			if r.URL.Path == "/api/v1/admin/setup-status" && r.Method == http.MethodGet {
				setup.status(w, r)
				return
			}
			if r.URL.Path == "/api/v1/admin/setup" && r.Method == http.MethodPost {
				setup.create(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/") {
				api.ServeHTTP(w, r)
				return
			}
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			if r.URL.Path == "/" {
				w.Header().Set("Cache-Control", "no-store")
			}
			files.ServeHTTP(w, r)
		})

		server := &http.Server{
			Addr:              *listen,
			Handler:           handler,
			ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout:       15 * time.Second,
			WriteTimeout:      20 * time.Second,
			IdleTimeout:       60 * time.Second,
			MaxHeaderBytes:    1 << 16,
		}
		if err := ctx.Err(); err != nil {
			return err
		}

		var restoreListener net.Listener

		if restoring {
			// Always invalidate historical administrator sessions.
			// Only the independently validated initiating session
			// may be reinserted, without extending its lifetime.
			if _, err := applyRestoreSessions(
				ctx, db, restoreContinuity,
				tlsIdentity.Certificate, time.Now,
			); err != nil {
				return err
			}

			restoreContinuity = nil

			// Check HTTPS listener availability before committing.
			restoreListener, err = net.Listen("tcp", *listen)
			if err != nil {
				return err
			}
			defer restoreListener.Close()

			if err := ctx.Err(); err != nil {
				return err
			}

			if err := storage.ReconcileAgentMaintenanceAfterRestore(
				ctx, db, time.Now().UTC(),
			); err != nil {
				return err
			}

			if err := finishActiveRestore(*backupDir); err != nil {
				return err
			}

			restoring = false

			server.TLSConfig = &tls.Config{
				Certificates: []tls.Certificate{tlsIdentity},
			}

			log.Print("HMA Next: restoration completed")
		}

		schedulerDone := make(chan struct{})

		go func() {
			defer close(schedulerDone)
			runConfiguredBackupScheduler(ctx, db, backup)
		}()

		log.Printf("HMA Next Manager: HTTPS listening on %s", *listen)

		return serveManagerHTTPS(
			ctx,
			stop,
			server,
			func() error {
				if restoreListener != nil {
					return server.ServeTLS(restoreListener, "", "")
				}
				return server.ListenAndServeTLS(serverCert, serverKey)
			},
			func() {
				<-schedulerDone
				backup.waitForManual()
			},
		)

	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

// initializeManagerForServe preserves the existing database and TLS identity
// before running any schema initialization for a different Manager version.
func initializeManagerForServe(
	ctx context.Context,
	dbPath, certPath, keyPath, tlsHost, backupDir, version string,
) (*sql.DB, string, string, error) {
	if err := prepareManagerMigration(
		ctx,
		dbPath,
		certPath,
		keyPath,
		backupDir,
		version,
	); err != nil {
		return nil, "", "", err
	}

	// Existing externally provisioned PEM files remain authoritative.
	// On a fresh Docker volume, create a stable local HTTPS identity.
	// Do not rotate on restart: Agents pin the trusted public certificate.
	serverCert, serverKey, err := prepareServeTLS(
		certPath,
		keyPath,
		tlsHost,
	)
	if err != nil {
		return nil, "", "", fmt.Errorf(
			"prepare server HTTPS identity: %w",
			err,
		)
	}

	db, err := openAuthDB(dbPath)
	if err != nil {
		return nil, "", "", err
	}

	initialized := false

	defer func() {
		if !initialized {
			_ = db.Close()
		}
	}()

	if err := storage.InitAgentSchema(ctx, db); err != nil {
		return nil, "", "", err
	}

	if err := storage.InvalidateAgentAPTAutoremove(ctx, db, time.Now().UTC()); err != nil {
		return nil, "", "", err
	}
	if err := storage.InitBackupSettingsSchema(ctx, db); err != nil {
		return nil, "", "", fmt.Errorf(
			"initialize backup settings: %w",
			err,
		)
	}

	if err := storage.InitAPTSettingsSchema(ctx, db); err != nil {
		return nil, "", "", fmt.Errorf(
			"initialize APT settings: %w",
			err,
		)
	}

	// Record the new version only after every schema has initialized.
	// A failure above leaves the pending migration and its backup intact.
	exists, state, err := storage.ReadManagerVersionState(
		ctx,
		dbPath,
	)
	if err != nil {
		return nil, "", "", err
	}

	if !exists {
		return nil, "", "", errors.New(
			"Manager initialization: database is missing",
		)
	}

	expected := storage.ManagerVersionState{
		InitializedVersion: version,
	}

	// Normal restarts with the same version need no metadata update.
	if state != expected {
		if err := storage.SaveManagerVersionState(
			ctx,
			db,
			expected,
		); err != nil {
			return nil, "", "", fmt.Errorf(
				"record initialized Manager version: %w",
				err,
			)
		}
	}

	if state.PendingVersion == version && state.MigrationBackup != "" {
		retainCompletedBackup(
			backupDir, backupMigration, state.MigrationBackup,
		)
	}

	initialized = true

	return db, serverCert, serverKey, nil
}

// requireInitializedManager prevents init-admin from bypassing the
// pre-migration backup and schema initialization performed by serve.
func requireInitializedManager(
	ctx context.Context,
	dbPath, version string,
) error {
	if err := validateManagerDatabasePath(dbPath); err != nil {
		return fmt.Errorf("init-admin: %w", err)
	}

	exists, state, err := storage.ReadManagerVersionState(
		ctx,
		dbPath,
	)
	if err != nil {
		return err
	}

	if !exists ||
		state.InitializedVersion != version ||
		state.PendingVersion != "" {
		return errors.New(
			"init-admin: start the current Manager version successfully before creating an administrator",
		)
	}

	return nil
}

func openAuthDB(path string) (*sql.DB, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("SQLite database path is required")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}

	db, err := storage.OpenSQLite(path)
	if err != nil {
		return nil, err
	}
	if err := storage.InitAuthSchema(context.Background(), db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}
