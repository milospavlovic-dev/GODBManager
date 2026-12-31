// Command godbmanager runs the GODBManager web database studio.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"godbmanager/internal/audit"
	"godbmanager/internal/auth"
	"godbmanager/internal/engine"
	"godbmanager/internal/engine/mssql"
	"godbmanager/internal/history"
	"godbmanager/internal/jobs"
	"godbmanager/internal/server"
	"godbmanager/internal/store"
	"godbmanager/web"
)

// version is set at build time via -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "godbmanager:", err)
		os.Exit(1)
	}
}

func run() error {
	addr := flag.String("addr", envOr("GODBM_ADDR", "127.0.0.1:7080"), "listen address; beyond loopback HTTPS is required")
	dataDir := flag.String("data", envOr("GODBM_DATA_DIR", "data"), "data directory (connections, keys, certificate)")
	servers := flag.String("servers", os.Getenv("GODBM_SERVERS"), "SQL Servers users may connect to, separated by semicolons, e.g. \"sql01;sql02,1500;sql03\\\\PROD\"; * allows any; required beyond loopback")
	domains := flag.String("domains", os.Getenv("GODBM_DOMAINS"), "more domains of Windows logins (user@domain), separated by semicolons; the domains of -servers are always allowed")
	tlsCert := flag.String("tls-cert", os.Getenv("GODBM_TLS_CERT"), "TLS certificate file (PEM)")
	tlsKey := flag.String("tls-key", os.Getenv("GODBM_TLS_KEY"), "TLS key file (PEM)")
	jobLimit := flag.Int("jobs-per-server", 3, "background jobs that may run on one SQL Server at the same time; the others wait")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println("godbmanager", version)
		return nil
	}

	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	host, _, err := net.SplitHostPort(*addr)
	if err != nil {
		return fmt.Errorf("bad -addr: %w", err)
	}
	ip := net.ParseIP(host)
	loopback := host == "localhost" || (ip != nil && ip.IsLoopback())
	if err := checkPair(*tlsCert, *tlsKey); err != nil {
		return err
	}

	unlock, err := lockData(*dataDir)
	if err != nil {
		return err
	}
	defer unlock()
	st, err := store.Open(*dataDir, os.Getenv("GODBM_MASTER_KEY"))
	if err != nil {
		return err
	}
	if os.Getenv("GODBM_MASTER_KEY") == "" {
		log.Info("saved passwords are encrypted with the key file in the data directory; set GODBM_MASTER_KEY to keep the key elsewhere", "dir", *dataDir)
	}

	certFile, keyFile := *tlsCert, *tlsKey
	if !loopback && certFile == "" {
		var created bool
		if certFile, keyFile, created, err = ensureSelfSigned(*dataDir, time.Now()); err != nil {
			if certFile == "" {
				return fmt.Errorf("create self-signed certificate: %w", err)
			}
			log.Warn("the self-signed TLS certificate expires soon and could not be renewed", "cert", certFile, "err", err)
		}
		if created {
			log.Warn("created a self-signed TLS certificate; browsers will warn until you trust it or give -tls-cert/-tls-key", "cert", certFile)
		}
	}

	eng := mssql.New()
	var allowed *server.AllowList
	if *servers != "" {
		if allowed, err = server.ParseAllowList(*servers, eng); err != nil {
			return err
		}
		allowed.AllowDomains(*domains)
	} else if !loopback {
		return errors.New("beyond loopback, list the SQL Servers users may connect to with -servers (or GODBM_SERVERS)")
	}

	scheme := "http"
	if certFile != "" {
		scheme = "https"
	}
	url := scheme + "://" + *addr + "/"

	// Bind first: a second instance must not replace the running one's link.
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	defer ln.Close()

	// On loopback, other users of this machine can reach the port too, so a
	// new browser gets in once through a link only this user can read.
	var link *auth.OpenLink
	if loopback {
		linkFile := filepath.Join(*dataDir, "open-link")
		defer os.Remove(linkFile)
		link = auth.NewOpenLink(func(token string) {
			l := url + "#open=" + token
			log.Info("to use GODBManager in a new browser, open this link once", "link", l)
			if err := writePrivate(linkFile, l+"\n"); err != nil {
				log.Warn("cannot write the link file", "err", err)
			}
		})
	}

	jobList, err := jobs.Open(filepath.Join(*dataDir, "jobs.jsonl"), *jobLimit, log)
	if err != nil {
		return err
	}
	defer func() {
		jctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := jobList.Close(jctx); err != nil {
			log.Warn("background jobs did not stop in time", "err", err)
		}
	}()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	app := server.New(ctx, server.Config{
		Store:    st,
		History:  history.New(filepath.Join(*dataDir, "history")),
		Audit:    audit.New(filepath.Join(*dataDir, "audit.jsonl")),
		Jobs:     jobList,
		Sessions: auth.NewSessions(),
		Limiter:  auth.NewLimiter(),
		Engines:  engine.NewRegistry(eng),
		Static:   web.FS(),
		Log:      log,
		Link:     link,
		Allowed:  allowed,
		Version:  version,
	})
	defer func() {
		// systemd waits a little longer than this, see install.sh.
		fctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		if err := app.Finish(fctx); err != nil {
			log.Error("stopped in the middle of a change", "err", err)
		}
	}()
	go app.SweepSessions(ctx)
	go app.CareForGroups(ctx)

	srv := &http.Server{
		Handler:           app.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
	}
	go func() {
		<-ctx.Done()
		stop() // the next Ctrl+C ends the program at once
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()

	log.Info("GODBManager listening", "version", version, "url", url)
	if certFile != "" {
		err = srv.ServeTLS(ln, certFile, keyFile)
	} else {
		err = srv.Serve(ln)
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// writePrivate replaces a file with one only this user can read.
func writePrivate(path, text string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.WriteFile(path, []byte(text), 0o600)
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
