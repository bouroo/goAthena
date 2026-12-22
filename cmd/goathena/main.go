// Command goathena is the single deployable: login, char and map roles chosen
// by config, plus schema migration.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"syscall"
	"time"

	"github.com/bouroo/goAthena/internal/auth"
	"github.com/bouroo/goAthena/internal/char"
	"github.com/bouroo/goAthena/internal/config"
	"github.com/bouroo/goAthena/internal/data"
	"github.com/bouroo/goAthena/internal/mapcache"
	gonet "github.com/bouroo/goAthena/internal/net"
	"github.com/bouroo/goAthena/internal/persistence"
	"github.com/bouroo/goAthena/internal/platform/health"
	"github.com/bouroo/goAthena/internal/platform/logging"
	"github.com/bouroo/goAthena/internal/platform/telemetry"
	"github.com/bouroo/goAthena/internal/protocol"
	"github.com/bouroo/goAthena/internal/session"
	"github.com/bouroo/goAthena/internal/world"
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

	if cfg.Protocol.OpcodeFile != "" {
		prof, err := protocol.LoadProfileFile(cfg.Protocol.OpcodeFile)
		if err != nil {
			return err
		}
		protocol.SetActiveProfile(prof)
	}

	log := logging.New(os.Stdout, cfg.Level(), cfg.Log.Format)
	slog.SetDefault(log)
	log.Info("protocol profile active", "packet_version", protocol.ActivePacketVersion(), "opcode_file", cfg.Protocol.OpcodeFile)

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
			Log:         log,
		}
		if cfg.Auth.IPBan {
			login.IPBans = persistence.IPBans{DB: db}
		}
		servers = append(servers, &gonet.Server{
			Addr:            cfg.Listen.Login,
			Name:            "login",
			Table:           protocol.TableLogin,
			Handler:         login,
			Log:             log,
			IdleTimeout:     cfg.Net.IdleTimeout,
			FrameRate:       cfg.Net.FrameRate,
			FrameBurst:      cfg.Net.FrameBurst,
			MaxPendingBytes: cfg.Net.MaxPendingBytes,
			WriteQueue:      cfg.Net.WriteQueue,
		})
	}

	if cfg.Role == config.RoleAll || cfg.Role == config.RoleChar {
		start := char.StartPoint{Map: cfg.Char.StartMap, X: cfg.Char.StartX, Y: cfg.Char.StartY}
		startItems, err := config.ParseStartItems(cfg.Char.StartItems)
		if err != nil {
			return nil, err
		}
		charSrv := &char.Server{
			Characters:   persistence.Characters{DB: db},
			Accounts:     persistence.Accounts{DB: db},
			Sessions:     shared.sessions,
			Zones:        shared.zones,
			Start:        start,
			StartItems:   startItemRows(startItems),
			DeleteOption: cfg.Char.DeleteOption,
			Inventory:    persistence.Items{DB: db},
			Log:          log,
		}
		servers = append(servers, &gonet.Server{
			Addr:            cfg.Listen.Char,
			Name:            "char",
			Table:           protocol.TableChar,
			Handler:         charSrv,
			Log:             log,
			IdleTimeout:     cfg.Net.IdleTimeout,
			FrameRate:       cfg.Net.FrameRate,
			FrameBurst:      cfg.Net.FrameBurst,
			MaxPendingBytes: cfg.Net.MaxPendingBytes,
			WriteQueue:      cfg.Net.WriteQueue,
		})
	}

	if cfg.Role == config.RoleAll || cfg.Role == config.RoleMap {
		mapSrv, err := newMapServer(ctx, cfg, db, shared, log)
		if err != nil {
			return nil, err
		}
		servers = append(servers, &gonet.Server{
			Addr:            cfg.Listen.Map,
			Name:            "map",
			Table:           protocol.TableMap,
			Handler:         mapSrv,
			Log:             log,
			IdleTimeout:     cfg.Net.IdleTimeout,
			FrameRate:       cfg.Net.FrameRate,
			FrameBurst:      cfg.Net.FrameBurst,
			MaxPendingBytes: cfg.Net.MaxPendingBytes,
			WriteQueue:      cfg.Net.WriteQueue,
		})
	}

	return servers, nil
}

// newMapServer builds the map role and claims the maps it serves in the zone
// directory, renewing the claim until the context ends.
func newMapServer(
	ctx context.Context,
	cfg config.Config,
	db *sql.DB,
	shared *stores,
	log *slog.Logger,
) (*world.Server, error) {
	grids := make(map[string]*mapcache.Map)
	if cfg.Map.Cache != "" {
		cache, err := mapcache.Open(cfg.Map.Cache)
		if err != nil {
			return nil, fmt.Errorf("map: open cache %s: %w", cfg.Map.Cache, err)
		}
		// Only the served maps are inflated: a cache holds every map of the
		// client, and this shard answers for its own list. A served map the
		// cache lacks is not fatal, because the shipped db/pre-re cache holds
		// eight town maps and not the training ground: it is served without
		// cell validation, and the warning says so.
		for _, name := range cfg.Map.Maps {
			if !cache.Has(name) {
				log.Warn("map not in the cache: its walks are not validated", "map", name, "cache", cfg.Map.Cache)
				continue
			}
			grid, err := cache.Load(name)
			if err != nil {
				return nil, fmt.Errorf("map: load %q from cache: %w", name, err)
			}
			grids[name] = grid
		}
		log.Info("map cache loaded", "path", cfg.Map.Cache, "maps", len(grids))
	} else if len(cfg.Map.Maps) > 0 {
		log.Warn("map.map_cache is empty: walk requests are not validated against a grid")
	}

	// The mob spawns and the game data behind them. Both are optional: a shard
	// with no spawn files serves an empty map, which is what the single-node
	// "all" role does before a spawn set is configured.
	wanted := make(map[string]bool, len(cfg.Map.Maps))
	for _, name := range cfg.Map.Maps {
		wanted[name] = true
	}
	spawns, err := loadSpawns(cfg, wanted, log)
	if err != nil {
		return nil, err
	}
	npcs, err := loadNPCs(cfg, wanted, log)
	if err != nil {
		return nil, err
	}
	mobs, items, jobs, exp, statPoints, attrFix, sizeFix := loadGameData(cfg.Map.DataDir, log)

	advertiseMap(ctx, cfg, shared.zones, log)
	return &world.Server{
		Characters: persistence.Characters{DB: db},
		Sessions:   shared.sessions,
		Zones:      shared.zones,
		Grids:      grids,
		Spawn:      world.Spawn{Map: cfg.Map.SpawnMap, X: cfg.Map.SpawnX, Y: cfg.Map.SpawnY},
		Spawns:     spawns,
		NPCs:       npcs,
		RespawnMS:  cfg.Map.RespawnMS,
		DropItem:   cfg.Map.DropItem,
		DropAmount: cfg.Map.DropAmount,
		Mobs:       mobs,
		Items:      items,
		Jobs:       jobs,
		Exp:        exp,
		StatPoints: statPoints,
		AttrFix:    attrFix,
		SizeFix:    sizeFix,
		Inventory:  persistence.Items{DB: db},
		Storage:    persistence.Items{DB: db},
		Context:    ctx,
		Log:        log,
	}, nil
}

// loadSpawns parses the configured spawn files for the served maps. A file that
// fails to parse stops the boot: a shard that silently spawns nothing looks
// exactly like an empty world.
func loadSpawns(cfg config.Config, wanted map[string]bool, log *slog.Logger) ([]world.SpawnPoint, error) {
	if len(cfg.Map.SpawnFiles) == 0 {
		return nil, nil
	}
	// mob_respawn_time's own floor: the parser rejects a line delay below it
	// and falls back to 5 s (src/map/npc.cpp:5283, conf/battle/monster.conf:333).
	const minRespawnMS = 1000
	spawns, err := world.LoadSpawnFiles(cfg.Map.SpawnFiles, wanted, minRespawnMS)
	if err != nil {
		return nil, fmt.Errorf("map spawns: %w", err)
	}
	// The fork's spawn scripts are named after a region and cover the maps
	// inside it: fields/prontera.txt has prt_fild00..prt_fild09 and no line for
	// the town. A served map that no file mentions stays empty, which is valid
	// but indistinguishable from a loader that quietly did nothing, so every
	// served map gets its own count and the empty ones get a warning.
	perMap := make(map[string]int, len(cfg.Map.Maps))
	for _, sp := range spawns {
		perMap[sp.Map] += sp.Count
	}
	for _, name := range sortedKeys(wanted) {
		if perMap[name] == 0 {
			log.Warn("no spawn line covers this served map: it stays empty",
				"map", name, "files", cfg.Map.SpawnFiles)
		}
	}
	log.Info("map spawns loaded", "files", len(cfg.Map.SpawnFiles), "lines", len(spawns),
		"mobs", perMap)
	return spawns, nil
}

// loadNPCs parses the configured NPC script files for the served maps. A file
// that fails to parse stops the boot: a script NPC that silently disappears
// looks exactly like a map that never had one.
func loadNPCs(cfg config.Config, wanted map[string]bool, log *slog.Logger) ([]world.NPC, error) {
	if len(cfg.Map.NPCFiles) == 0 {
		return nil, nil
	}
	npcs, err := world.LoadNPCs(cfg.Map.NPCFiles, wanted)
	if err != nil {
		return nil, fmt.Errorf("map npcs: %w", err)
	}
	perMap := make(map[string]int, len(cfg.Map.Maps))
	for _, n := range npcs {
		perMap[n.Map]++
	}
	log.Info("map npcs loaded", "files", len(cfg.Map.NPCFiles), "npc", perMap)
	return npcs, nil
}

// sortedKeys is the served map list in a stable order, for log comparison.
func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// startItemRows converts the config's triples into the char role's rows.
func startItemRows(items []config.StartItem) []char.StartItem {
	if len(items) == 0 {
		return nil
	}
	out := make([]char.StartItem, len(items))
	for i, it := range items {
		out[i] = char.StartItem{ItemID: it.ItemID, Amount: it.Amount, Equip: it.Equip}
	}
	return out
}

// loadGameData reads the mob, item, job and experience databases. A missing or
// unreadable tree is a warning, not a stop: the shard still spawns and drops,
// with the packet defaults, an ETC drop type, a bare hand's 500 ms and no next
// level requirement.
func loadGameData(dir string, log *slog.Logger) (*data.Mobs, *data.Items, *data.JobStats, *data.ExpTable, *data.StatPoints, *data.AttrTable, data.SizeTable) {
	if dir == "" {
		log.Warn("map.data_dir is empty: mob stats, item types and job tables use their defaults")
		return nil, nil, nil, nil, nil, nil, nil
	}
	root, err := data.Open(dir)
	if err != nil {
		log.Warn("map data dir unusable: defaults apply", "dir", dir, "err", err)
		return nil, nil, nil, nil, nil, nil, nil
	}
	// Items first: a mob's drop table names its drops, so the mob load needs
	// the item index to resolve them.
	items, err := root.LoadItems()
	if err != nil {
		log.Warn("item database unusable", "dir", dir, "err", err)
		items = nil
	}
	mobs, err := root.LoadMobs(items)
	if err != nil {
		log.Warn("mob database unusable", "dir", dir, "err", err)
		mobs = nil
	}
	jobs, err := root.LoadJobs()
	if err != nil {
		log.Warn("job database unusable", "dir", dir, "err", err)
		jobs = nil
	}
	exp, err := root.LoadExp()
	if err != nil {
		log.Warn("experience table unusable", "dir", dir, "err", err)
		exp = nil
	}
	// statpoint.yml is optional: without it a level-up grants no status
	// points, which is the fork's own get_table_point answer for a missing
	// level (src/map/pc.cpp:8808).
	statPoints, err := root.LoadStatPoints()
	if err != nil {
		log.Warn("statpoint table unusable", "dir", dir, "err", err)
		statPoints = nil
	}
	var attrFix *data.AttrTable
	if tbl, err := root.LoadAttrFix(); err != nil {
		log.Warn("attr_fix table unusable", "dir", dir, "err", err)
	} else {
		attrFix = &tbl
	}
	sizeFix, err := root.LoadSizeFix()
	if err != nil {
		log.Warn("size_fix table unusable", "dir", dir, "err", err)
		sizeFix = nil
	}
	return mobs, items, jobs, exp, statPoints, attrFix, sizeFix
}

// advertiseMap claims every configured map at this shard's listener address,
// then renews the claims until ctx ends: the directory entries carry a TTL, so
// a shard that dies stops being resolvable. Without a shared store the zone
// directory is static and the claims come from zone.maps instead.
func advertiseMap(ctx context.Context, cfg config.Config, zones *zone.Directory, log *slog.Logger) {
	if len(cfg.Map.Maps) == 0 {
		return
	}
	ip := cfg.Zone.Default.IP
	if net.ParseIP(ip) == nil {
		// zone.default is only validated when it carries a port, and an
		// unparsable address would make the char role refuse the handoff.
		ip = "127.0.0.1"
	}
	port := portOf(cfg.Listen.Map)
	if port == 0 {
		log.Error("map: the listener address has no port, cannot claim maps", "addr", cfg.Listen.Map)
		return
	}
	endpoint := zone.Endpoint{IP: ip, Port: port}

	claim := func() {
		for _, name := range cfg.Map.Maps {
			if err := zones.Register(ctx, name, endpoint); err != nil {
				if errors.Is(err, zone.ErrNoStore) {
					return
				}
				log.Error("map: claim failed", "map", name, "endpoint", endpoint.Addr(), "err", err)
			}
		}
	}
	claim()
	go func() {
		ticker := time.NewTicker(zoneTTL / 3)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				claim()
			}
		}
	}()
	log.Info("maps claimed", "maps", cfg.Map.Maps, "endpoint", endpoint.Addr())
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
	mux.HandleFunc("GET /version", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(telemetry.Info())
	})
	return mux
}
