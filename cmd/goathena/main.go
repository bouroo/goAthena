// Command goathena is the single deployable: login, char and map roles chosen
// by config, plus schema migration.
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
	"syscall"
	"time"

	"github.com/bouroo/goAthena/internal/auth"
	"github.com/bouroo/goAthena/internal/char"
	"github.com/bouroo/goAthena/internal/config"
	gonet "github.com/bouroo/goAthena/internal/net"
	"github.com/bouroo/goAthena/internal/persistence"
	"github.com/bouroo/goAthena/internal/platform/health"
	"github.com/bouroo/goAthena/internal/platform/logging"
	"github.com/bouroo/goAthena/internal/platform/telemetry"
	"github.com/bouroo/goAthena/internal/protocol"
	"github.com/bouroo/goAthena/internal/session"
	"github.com/bouroo/goAthena/internal/zone"
	"github.com/valkey-io/valkey-go"
)

// zoneTTL is how long a map shard's registration in the zone directory lives.
// A shard that dies stops renewing it and the entry disappears.
const zoneTTL = time.Minute

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "goathena:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: goathena <serve|migrate> [flags]")
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	configPath := fs.String("config", "", "path to config.yaml (defaults + GOATHENA_* env when empty)")
	role := fs.String("role", "", "override role: all, login, char or map")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}

	switch args[0] {
	case "serve":
		return serve(*configPath, *role)
	case "migrate":
		return migrate(*configPath)
	default:
		return fmt.Errorf("unknown command %q: want serve or migrate", args[0])
	}
}

func serve(configPath, roleOverride string) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	if roleOverride != "" {
		cfg.Role = config.Role(roleOverride)
		if err := cfg.Validate(); err != nil {
			return err
		}
	}

	log := logging.New(os.Stdout, cfg.Level(), cfg.Log.Format)
	slog.SetDefault(log)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	tel, err := telemetry.Setup(ctx, cfg.Telemetry)
	if err != nil {
		return err
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := tel.Shutdown(shutdownCtx); err != nil {
			log.Error("telemetry shutdown", "err", err)
		}
	}()

	if cfg.Database.DSN == "" {
		return errors.New("database.dsn is required (config or GOATHENA_DATABASE_DSN)")
	}

	ready := health.NewRegistry()
	db, err := persistence.Open(ctx, cfg.Database.DSN)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	ready.Add("database", db.PingContext)

	shared, valkeyCheck, closeStore, err := openStores(ctx, cfg, log)
	if err != nil {
		return err
	}
	defer closeStore()
	if valkeyCheck != nil {
		ready.Add("valkey", valkeyCheck)
	}

	gameServers, err := buildGameServers(ctx, cfg, db, shared, log)
	if err != nil {
		return err
	}

	return runServers(ctx, cfg, gameServers, ready, tel, log)
}

// runServers runs the control plane and the game listeners until the context
// is cancelled or a listener fails.
func runServers(
	ctx context.Context,
	cfg config.Config,
	gameServers []*gonet.Server,
	ready *health.Registry,
	tel telemetry.Provider,
	log *slog.Logger,
) error {
	srv := &http.Server{
		Addr:              cfg.HTTP.Addr,
		Handler:           controlPlane(ready, tel),
		ReadHeaderTimeout: 5 * time.Second,
	}
	errCh := make(chan error, len(gameServers)+1)
	go func() {
		log.Info("control plane listening", "addr", cfg.HTTP.Addr, "role", cfg.Role)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	for _, gs := range gameServers {
		go func(gs *gonet.Server) {
			log.Info("game listener started", "server", gs.Name, "addr", gs.Addr)
			if err := gs.Serve(ctx); err != nil {
				errCh <- err
			}
		}(gs)
	}

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}

	log.Info("shutting down")
	for _, gs := range gameServers {
		gs.Close()
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

// buildGameServers assembles the listeners this process runs. A role that is
// not selected does not open a port.
func buildGameServers(
	ctx context.Context,
	cfg config.Config,
	db *sql.DB,
	shared *stores,
	log *slog.Logger,
) ([]*gonet.Server, error) {
	var servers []*gonet.Server

	if cfg.Role == config.RoleAll || cfg.Role == config.RoleLogin {
		login := &auth.LoginServer{
			Auth: auth.Authenticator{
				Accounts:     persistence.Accounts{DB: db},
				MD5Passwords: cfg.Auth.MD5Passwords,
			},
			Sessions:    shared.sessions,
			CharServers: charServers(cfg),
			SessionTTL:  cfg.Auth.SessionTTL,
			Context:     ctx,
			Log:         log,
		}
		if cfg.Auth.IPBan {
			login.IPBans = persistence.IPBans{DB: db}
		}
		servers = append(servers, &gonet.Server{
			Addr:        cfg.Listen.Login,
			Name:        "login",
			Table:       protocol.TableLogin,
			Handler:     login,
			Log:         log,
			IdleTimeout: time.Minute,
		})
	}

	if cfg.Role == config.RoleAll || cfg.Role == config.RoleChar {
		charSrv := &char.Server{
			Characters: persistence.Characters{DB: db},
			Accounts:   persistence.Accounts{DB: db},
			Sessions:   shared.sessions,
			Zones:      shared.zones,
			Context:    ctx,
			Log:        log,
		}
		servers = append(servers, &gonet.Server{
			Addr:        cfg.Listen.Char,
			Name:        "char",
			Table:       protocol.TableChar,
			Handler:     charSrv,
			Log:         log,
			IdleTimeout: time.Minute,
		})
	}

	return servers, nil
}

// stores holds the state the roles share through the shared store.
type stores struct {
	sessions session.Store
	zones    *zone.Directory
}

// openStores connects the shared store that carries login sessions
// between the login and char roles. Without a Valkey address the sessions
// stay in process memory, which only works when both roles run in one
// process.
func openStores(ctx context.Context, cfg config.Config, log *slog.Logger) (*stores, health.Check, func(), error) {
	static := make(map[string]zone.Endpoint, len(cfg.Zone.Maps))
	for name, s := range cfg.Zone.Maps {
		static[name] = zone.Endpoint{IP: s.IP, Port: s.Port}
	}
	fallback := zone.Endpoint{IP: cfg.Zone.Default.IP, Port: cfg.Zone.Default.Port}
	if fallback.Port == 0 {
		fallback = zone.Endpoint{IP: "127.0.0.1", Port: portOf(cfg.Listen.Map)}
	}

	if cfg.Valkey.Addr == "" {
		log.Warn("valkey.addr is empty: login sessions stay in process memory")
		return &stores{
			sessions: session.NewMemory(),
			zones:    zone.New(static, fallback),
		}, nil, func() {}, nil
	}
	client, err := valkey.NewClient(valkey.ClientOption{
		InitAddress: []string{cfg.Valkey.Addr},
		Password:    cfg.Valkey.Password,
	})
	if err != nil {
		return nil, nil, nil, fmt.Errorf("valkey: connect %s: %w", cfg.Valkey.Addr, err)
	}
	if err := client.Do(ctx, client.B().Ping().Build()).Error(); err != nil {
		client.Close()
		return nil, nil, nil, fmt.Errorf("valkey: ping %s: %w", cfg.Valkey.Addr, err)
	}
	check := func(ctx context.Context) error {
		return client.Do(ctx, client.B().Ping().Build()).Error()
	}
	return &stores{
		sessions: session.NewValkey(client, cfg.Auth.SessionTTL),
		zones:    zone.WithStore(client, static, fallback, zoneTTL),
	}, check, func() { client.Close() }, nil
}

// charServers is the list of char servers the login role advertises. Without
// an explicit list the local char listener is advertised, which is the single
// node deployment.
func charServers(cfg config.Config) []protocol.CharServer {
	if len(cfg.Auth.CharServers) == 0 {
		port := portOf(cfg.Listen.Char)
		if port == 0 {
			return nil
		}
		return []protocol.CharServer{{
			IP:   [4]byte{127, 0, 0, 1},
			Port: port,
			Name: "char",
		}}
	}
	out := make([]protocol.CharServer, 0, len(cfg.Auth.CharServers))
	for _, s := range cfg.Auth.CharServers {
		ip := net.ParseIP(s.IP).To4()
		if ip == nil {
			continue
		}
		out = append(out, protocol.CharServer{
			IP:   [4]byte{ip[0], ip[1], ip[2], ip[3]},
			Port: s.Port,
			Name: s.Name,
		})
	}
	return out
}

// portOf reads the port of an address such as ":6121".
func portOf(addr string) uint16 {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return 0
	}
	return uint16(n)
}

// migrate applies the embedded schema migrations and reports the resulting
// version. It runs with the same config resolution as serve so a deployment can
// point both at one config file.
func migrate(configPath string) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	log := logging.New(os.Stdout, cfg.Level(), cfg.Log.Format)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if cfg.Database.DSN == "" {
		return errors.New("database.dsn is required (config or GOATHENA_DATABASE_DSN)")
	}
	db, err := persistence.Open(ctx, cfg.Database.DSN)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	m := &persistence.Migrator{DB: db, Log: log}
	if err := m.Up(ctx); err != nil {
		return err
	}
	v, err := m.Version(ctx)
	if err != nil {
		return err
	}
	log.Info("schema up to date", "version", v)
	return nil
}

func controlPlane(ready *health.Registry, tel telemetry.Provider) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/", ready.Handler())
	mux.Handle("GET /metrics", tel.Metrics())
	return mux
}
