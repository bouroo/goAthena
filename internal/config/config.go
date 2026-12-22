// Package config loads the process configuration: YAML file plus GOATHENA_*
// environment overrides, validated at boot so a bad config fails fast.
package config

import (
	"encoding"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"reflect"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// EnvPrefix is the prefix every environment override carries.
const EnvPrefix = "GOATHENA"

// durationType is the reflect type of time.Duration, so an environment
// override may be written as "5m" instead of nanoseconds.
var durationType = reflect.TypeOf(time.Duration(0))

// Role names the process role. `all` runs login, char and map in one process.
type Role string

// Roles the binary accepts.
const (
	RoleAll   Role = "all"
	RoleLogin Role = "login"
	RoleChar  Role = "char"
	RoleMap   Role = "map"
)

// Config is the whole process configuration.
type Config struct {
	Role      Role      `yaml:"role" env:"ROLE"`
	Log       Log       `yaml:"log"`
	HTTP      HTTP      `yaml:"http"`
	Telemetry Telemetry `yaml:"telemetry"`
	Database  Database  `yaml:"database"`
	Valkey    Valkey    `yaml:"valkey"`
	Auth      Auth      `yaml:"auth"`
	Zone      Zone      `yaml:"zone"`
	Char      Char      `yaml:"char"`
	Map       Map       `yaml:"map"`
	Listen    Listen    `yaml:"listen"`
	Net       Net       `yaml:"net"`
}

// Valkey is the shared store: login sessions and the zone directory.
type Valkey struct {
	// Addr is the Valkey endpoint. An empty address keeps the sessions in
	// process memory, which only works when the login and char roles run in
	// the same process.
	Addr string `yaml:"addr" env:"VALKEY_ADDR"`
	// Password is the AUTH password, empty when the server has none.
	Password string `yaml:"password" env:"VALKEY_PASSWORD"`
}

// Auth configures the login role.
type Auth struct {
	// MD5Passwords mirrors login_athena.conf's use_MD5_passwords: the
	// account table stores the MD5 digest of the password.
	MD5Passwords bool `yaml:"md5_passwords" env:"AUTH_MD5_PASSWORDS"`
	// IPBan enables the ipbanlist check on the connecting address.
	IPBan bool `yaml:"ip_ban" env:"AUTH_IP_BAN"`
	// SessionTTL is how long a minted login session stays claimable by a
	// char server. rAthena's AUTH_TIMEOUT is five minutes.
	SessionTTL time.Duration `yaml:"session_ttl" env:"AUTH_SESSION_TTL"`
	// CharServers are the char servers advertised to clients. When empty,
	// the local char listener is advertised.
	CharServers CharServers `yaml:"char_servers" env:"AUTH_CHAR_SERVERS"`
}

// Server is one advertised game server endpoint.
//
// The env tags reach zone.default only: walkEnv descends into structs but
// never into slices or maps, so the Server elements of auth.char_servers
// and zone.maps carry tags nothing reads — that slice has
// GOATHENA_AUTH_CHAR_SERVERS instead and zone.maps stays file-only.
type Server struct {
	Name string `yaml:"name"`
	IP   string `yaml:"ip" env:"ZONE_DEFAULT_IP"`
	Port uint16 `yaml:"port" env:"ZONE_DEFAULT_PORT"`
}

// CharServers is auth.char_servers, the endpoints the login role advertises
// in AC_ACCEPT_LOGIN. GOATHENA_AUTH_CHAR_SERVERS replaces the file's list
// with a comma-separated one, because the env walk never reaches slice
// elements: "ip:port" or "name:ip:port" per entry. The literal IPv4 per
// entry is what the packet carries — clients never resolve a DNS name for
// the handoff (protocol.CharServer, internal/auth AC_ACCEPT_LOGIN).
type CharServers []Server

// UnmarshalText parses the comma-separated override. Every entry must carry
// an ip and a port; the name prefix is optional. An error names the offending
// entry, and setLeaf wraps it with the variable name.
func (cs *CharServers) UnmarshalText(text []byte) error {
	raw := strings.TrimSpace(string(text))
	if raw == "" {
		*cs = nil
		return nil
	}
	var out CharServers
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			return fmt.Errorf("empty entry in %q", string(text))
		}
		parts := strings.Split(entry, ":")
		if len(parts) == 2 {
			parts = append([]string{""}, parts...)
		}
		if len(parts) != 3 {
			return fmt.Errorf("%q is not ip:port or name:ip:port", entry)
		}
		name, host, port := parts[0], parts[1], parts[2]
		if net.ParseIP(host) == nil {
			return fmt.Errorf("%q: %q is not an ip address", entry, host)
		}
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return fmt.Errorf("%q: %q is not a port", entry, port)
		}
		out = append(out, Server{Name: name, IP: host, Port: uint16(n)})
	}
	*cs = out
	return nil
}

// Zone is the map directory: which map server serves which map.
type Zone struct {
	// Default is the endpoint used for a map no shard has claimed. When the
	// port is zero the local map listener is used.
	Default Server `yaml:"default"`
	// Maps are the endpoints of the maps this deployment serves. A map shard
	// registers itself in the shared store; this table is the fallback.
	Maps map[string]Server `yaml:"maps"`
}

// Map configures the map role.
type Map struct {
	// Maps are the map names this shard serves. The shard registers each one
	// in the zone directory at its own listener address. An empty list is
	// valid: the role still boots, it just claims no map, which is what the
	// single-node "all" role needs before a map set is configured.
	// GOATHENA_MAP_MAPS is a comma-separated list, which is how the
	// two-shard compose stack gives each map process its own set.
	Maps []string `yaml:"maps" env:"MAP_MAPS"`
	// Cache is the path to db/pre-re/map_cache.dat. An empty path serves the
	// maps without cell validation.
	Cache string `yaml:"map_cache" env:"MAP_CACHE"`
	// SpawnMap and SpawnX/SpawnY are where a character without a stored
	// position starts. An empty map name means rAthena's prontera 156,191;
	// a zero coordinate means the middle of the map rAthena warps to.
	SpawnMap string `yaml:"spawn_map" env:"MAP_SPAWN_MAP"`
	SpawnX   uint16 `yaml:"spawn_x"`
	SpawnY   uint16 `yaml:"spawn_y"`

	// SpawnFiles are the npc/pre-re/mobs files this shard loads. The mob tree
	// mixes `monster` lines with `script` NPCs, and M5's parser is strict, so
	// a deployment names the files it wants spawned instead of a directory.
	// Every line of a named file must be a monster/boss_monster line or the
	// boot fails with file:line.
	SpawnFiles []string `yaml:"spawn_files" env:"MAP_SPAWN_FILES"`
	// NPCFiles are the `script` NPC files this shard loads. They are parsed
	// by the separate NPC loader, which skips `duplicate(...)` lines and
	// refuses every other command with file:line. Kept apart from
	// SpawnFiles because a spawn file must hold only monster lines.
	NPCFiles []string `yaml:"npc_files" env:"MAP_NPC_FILES"`
	// RespawnMS is the delay a spawn line without one uses, and the floor for
	// a line's own delay (rAthena's mob_respawn_time default 5000 in
	// npc_parse_mob, floor 1000 in conf/battle/monster.conf).
	RespawnMS int64 `yaml:"respawn_ms" env:"MAP_RESPAWN_MS"`
	// DropItem and DropAmount are the fixed 100% drop M5 puts on the floor for
	// every mob death. M6/M7 replace both with the itemdb drop table.
	DropItem   uint32 `yaml:"drop_item" env:"MAP_DROP_ITEM"`
	DropAmount uint16 `yaml:"drop_amount" env:"MAP_DROP_AMOUNT"`
	// DataDir is the rAthena db/pre-re tree: mob_db.yml for the spawn stats
	// and item_db_*.yml for the dropped item's type. Empty leaves every mob at
	// the packet defaults.
	DataDir string `yaml:"data_dir" env:"MAP_DATA_DIR"`
}

// Char configures the char role.
type Char struct {
	// StartMap and StartX/StartY are where a new character is created. The
	// default is a map the shipped map_cache.dat and the fork's spawn scripts
	// both cover, so the default login → walk → spawn path is validated. Set
	// them to rAthena's char_athena.conf start_point_pre (new_1-1,53,111) only
	// with a map cache compiled for the training ground: the shipped cache has
	// no new_1-1, so walks there are unvalidated and no spawn covers it.
	StartMap string `yaml:"start_map" env:"CHAR_START_MAP"`
	StartX   uint16 `yaml:"start_x" env:"CHAR_START_X"`
	StartY   uint16 `yaml:"start_y" env:"CHAR_START_Y"`
	// StartItems is char_athena.conf's start_items: "<id>,<amount>,<equip>"
	// triples separated by ':'. The equip field is the EQP_* mask the item is
	// created equipped with, 0 for a loose item.
	StartItems string `yaml:"start_items" env:"CHAR_START_ITEMS"`
	// DeleteOption mirrors char_athena.conf's char_del_option: 1 checks the
	// account's email, 2 checks the birthdate (YY-MM-DD). Zero defaults to 2.
	DeleteOption uint8 `yaml:"delete_option" env:"CHAR_DELETE_OPTION"`
}

// ParseStartItems reads char_athena.conf's `start_items` format
// (`1201,1,2:2301,1,16`) into item rows. The position is the EQP_* bitmask the
// row is created equipped with; rAthena inserts it into the inventory as-is
// (src/char/char.cpp:1518). An amount of zero or a bare id is refused: the
// fork's parser requires all three fields.
func ParseStartItems(spec string) ([]StartItem, error) {
	if strings.TrimSpace(spec) == "" {
		return nil, nil
	}
	var out []StartItem
	for _, triple := range strings.Split(spec, ":") {
		triple = strings.TrimSpace(triple)
		if triple == "" {
			continue
		}
		parts := strings.Split(triple, ",")
		if len(parts) != 3 {
			return nil, fmt.Errorf("char.start_items: %q is not <id>,<amount>,<equip>", triple)
		}
		id, err := strconv.ParseUint(strings.TrimSpace(parts[0]), 10, 32)
		if err != nil || id == 0 {
			return nil, fmt.Errorf("char.start_items: %q has no item id", triple)
		}
		amount, err := strconv.ParseUint(strings.TrimSpace(parts[1]), 10, 16)
		if err != nil || amount == 0 {
			return nil, fmt.Errorf("char.start_items: %q has no amount", triple)
		}
		equip, err := strconv.ParseUint(strings.TrimSpace(parts[2]), 10, 32)
		if err != nil {
			return nil, fmt.Errorf("char.start_items: %q has no equip position", triple)
		}
		out = append(out, StartItem{ItemID: uint32(id), Amount: uint16(amount), Equip: uint32(equip)})
	}
	return out, nil
}

// StartItem is one starting-inventory row.
type StartItem struct {
	ItemID uint32
	Amount uint16
	Equip  uint32
}

// Log configures the slog handler.
type Log struct {
	Level  string `yaml:"level" env:"LOG_LEVEL"`
	Format string `yaml:"format" env:"LOG_FORMAT"`
}

// HTTP is the control plane: healthz, readyz, metrics.
type HTTP struct {
	Addr string `yaml:"addr" env:"HTTP_ADDR"`
}

// Telemetry configures OTLP trace export. An empty endpoint disables it.
type Telemetry struct {
	ServiceName  string `yaml:"service_name" env:"TELEMETRY_SERVICE_NAME"`
	OTLPEndpoint string `yaml:"otlp_endpoint" env:"TELEMETRY_OTLP_ENDPOINT"`
	Insecure     bool   `yaml:"insecure" env:"TELEMETRY_INSECURE"`
}

// Database is the MariaDB connection used by every role.
type Database struct {
	DSN string `yaml:"dsn" env:"DATABASE_DSN"`
}

// Listen holds the game client listener addresses.
type Listen struct {
	Login string `yaml:"login" env:"LISTEN_LOGIN"`
	Char  string `yaml:"char" env:"LISTEN_CHAR"`
	Map   string `yaml:"map" env:"LISTEN_MAP"`
}

// Net configures the per-connection limits every game listener enforces.
type Net struct {
	// IdleTimeout bounds a connection that delivers no complete frame. The
	// stamp only moves on decoded frames, so a client dribbling partial bytes
	// never stays alive. <= 0 disables the reaper.
	IdleTimeout time.Duration `yaml:"idle_timeout" env:"NET_IDLE_TIMEOUT"`
	// FrameRate is the sustained inbound frames per second one connection may
	// send; a token bucket refills at this rate. <= 0 disables the limit.
	FrameRate int `yaml:"frame_rate" env:"NET_FRAME_RATE"`
	// FrameBurst is the bucket capacity, i.e. how many frames a connection may
	// send at once. <= 0 means twice FrameRate.
	FrameBurst int `yaml:"frame_burst" env:"NET_FRAME_BURST"`
	// MaxPendingBytes bounds the bytes received but not yet forming a complete
	// frame, per connection. A client that never completes a frame must not
	// grow the server's memory.
	MaxPendingBytes int `yaml:"max_pending_bytes" env:"NET_MAX_PENDING_BYTES"`
	// WriteQueue is the per-session outbound buffer depth. <= 0 keeps the
	// package default of 64.
	WriteQueue int `yaml:"write_queue" env:"NET_WRITE_QUEUE"`
}

// Default returns the configuration used when no file is given.
func Default() Config {
	return Config{
		Role: RoleAll,
		Log:  Log{Level: "info", Format: "json"},
		HTTP: HTTP{Addr: ":8080"},
		Telemetry: Telemetry{
			ServiceName: "goathena",
			Insecure:    true,
		},
		Valkey: Valkey{Addr: "127.0.0.1:6379"},
		Auth: Auth{
			IPBan:      true,
			SessionTTL: 5 * time.Minute,
		},
		Char: Char{
			StartMap: DefaultStartMap,
			StartX:   DefaultStartX,
			StartY:   DefaultStartY,
			// char_athena.conf's start_items_pre: the Knife at EQP_WEAPON and
			// the Cotton Shirt at EQP_ARMOR (conf/char_athena.conf:125),
			// which the fork's default build uses nothing else of.
			StartItems:   "1201,1,2:2301,1,16",
			DeleteOption: 2,
		},
		Listen: Listen{Login: ":6900", Char: ":6121", Map: ":5121"},
		Net: Net{
			IdleTimeout:     time.Minute,
			FrameRate:       200,
			FrameBurst:      400,
			MaxPendingBytes: 65536,
			WriteQueue:      64,
		},
	}
}

// The default new-character position. prontera is in the shipped
// db/pre-re/map_cache.dat and the fork's npc/pre-re/mobs/citycleaners.txt, so
// the default path validates cells and has a spawn. rAthena's own
// char_athena.conf start_point_pre (new_1-1,53,111) is not usable out of the
// box: the shipped cache has no new_1-1.
const (
	DefaultStartMap = "prontera"
	DefaultStartX   = 156
	DefaultStartY   = 191
)

// Load reads path (empty means defaults only), applies GOATHENA_* overrides and
// validates the result.
func Load(path string) (Config, error) {
	cfg := Default()
	if path != "" {
		raw, err := os.ReadFile(path) //nolint:gosec // operator-provided config path
		if err != nil {
			return Config{}, fmt.Errorf("read config: %w", err)
		}
		if err := yaml.Unmarshal(raw, &cfg); err != nil {
			return Config{}, fmt.Errorf("parse config %s: %w", path, err)
		}
	}
	if err := applyEnv(&cfg, os.LookupEnv); err != nil {
		return Config{}, err
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate rejects configurations the process cannot run with.
func (c Config) Validate() error {
	var errs []error
	errs = append(errs, c.validateRole()...)
	errs = append(errs, c.validateLog()...)
	errs = append(errs, c.validateHTTP()...)
	errs = append(errs, c.validateAuth()...)
	errs = append(errs, c.validateZone()...)
	errs = append(errs, c.validateChar()...)
	errs = append(errs, c.validateMap()...)
	errs = append(errs, c.validateNet()...)
	return errors.Join(errs...)
}

func (c Config) validateRole() []error {
	switch c.Role {
	case RoleAll, RoleLogin, RoleChar, RoleMap:
		return nil
	default:
		return []error{fmt.Errorf("role %q: want one of all, login, char, map", c.Role)}
	}
}

func (c Config) validateLog() []error {
	var errs []error
	if _, err := parseLevel(c.Log.Level); err != nil {
		errs = append(errs, err)
	}
	switch c.Log.Format {
	case "json", "text":
	default:
		errs = append(errs, fmt.Errorf("log.format %q: want json or text", c.Log.Format))
	}
	return errs
}

func (c Config) validateHTTP() []error {
	var errs []error
	if c.HTTP.Addr == "" {
		errs = append(errs, errors.New("http.addr: must not be empty"))
	}
	if c.Telemetry.OTLPEndpoint != "" && c.Telemetry.ServiceName == "" {
		errs = append(errs, errors.New("telemetry.service_name: required when an OTLP endpoint is set"))
	}
	return errs
}

func (c Config) validateAuth() []error {
	var errs []error
	if c.Auth.SessionTTL <= 0 {
		errs = append(errs, errors.New("auth.session_ttl: must be positive"))
	}
	for i, s := range c.Auth.CharServers {
		if s.Port == 0 {
			errs = append(errs, fmt.Errorf("auth.char_servers[%d].port: must not be zero", i))
		}
		if net.ParseIP(s.IP) == nil {
			errs = append(errs, fmt.Errorf("auth.char_servers[%d].ip: %q is not an ip address", i, s.IP))
		}
	}
	return errs
}

func (c Config) validateZone() []error {
	var errs []error
	if c.Zone.Default.Port != 0 && net.ParseIP(c.Zone.Default.IP) == nil {
		errs = append(errs, fmt.Errorf("zone.default.ip: %q is not an ip address", c.Zone.Default.IP))
	}
	for name, s := range c.Zone.Maps {
		if s.Port == 0 {
			errs = append(errs, fmt.Errorf("zone.maps[%q].port: must not be zero", name))
		}
		if net.ParseIP(s.IP) == nil {
			errs = append(errs, fmt.Errorf("zone.maps[%q].ip: %q is not an ip address", name, s.IP))
		}
	}
	return errs
}

func (c Config) validateMap() []error {
	var errs []error
	for i, name := range c.Map.Maps {
		if name == "" {
			errs = append(errs, fmt.Errorf("map.maps[%d]: must not be empty", i))
		}
	}
	if (c.Map.SpawnX == 0) != (c.Map.SpawnY == 0) {
		errs = append(errs, errors.New("map.spawn_x and map.spawn_y: set both or neither"))
	}
	for i, f := range c.Map.SpawnFiles {
		if f == "" {
			errs = append(errs, fmt.Errorf("map.spawn_files[%d]: must not be empty", i))
		}
	}
	for i, f := range c.Map.NPCFiles {
		if f == "" {
			errs = append(errs, fmt.Errorf("map.npc_files[%d]: must not be empty", i))
		}
	}
	if c.Map.RespawnMS < 0 {
		errs = append(errs, errors.New("map.respawn_ms: must not be negative"))
	}
	if c.Map.DropItem > 0 && c.Map.DropAmount == 0 {
		// A drop of zero would be an entity the client draws with no amount;
		// the shard defaults it, and the config says so instead of hiding it.
		errs = append(errs, errors.New("map.drop_amount: set the amount for map.drop_item"))
	}
	return errs
}

func (c Config) validateChar() []error {
	var errs []error
	if c.Char.StartMap == "" {
		errs = append(errs, errors.New("char.start_map: must not be empty"))
	}
	if c.Char.StartX == 0 || c.Char.StartY == 0 {
		errs = append(errs, errors.New("char.start_x and char.start_y: must be set"))
	}
	if _, err := ParseStartItems(c.Char.StartItems); err != nil {
		errs = append(errs, err)
	}
	if c.Char.DeleteOption != 0 && c.Char.DeleteOption != 1 && c.Char.DeleteOption != 2 {
		errs = append(errs, fmt.Errorf("char.delete_option %d: want 1 (email) or 2 (birthdate)", c.Char.DeleteOption))
	}
	return errs
}

// minPendingFrameBytes is the total wire length of the biggest legal frame:
// protocol.MaxFrameSize (32768, rAthena's clif.cpp ceiling) already includes
// the 2-byte opcode and the 2-byte length prefix, so a pending buffer holding
// one incomplete maximum-size frame needs at most 32768 bytes. Spelled out
// locally because this package must not import internal/protocol.
const minPendingFrameBytes = 32768

func (c Config) validateNet() []error {
	var errs []error
	if c.Net.FrameRate < 0 {
		errs = append(errs, errors.New("net.frame_rate: must not be negative"))
	}
	if c.Net.FrameBurst < 0 {
		errs = append(errs, errors.New("net.frame_burst: must not be negative"))
	}
	if c.Net.FrameRate > 0 && c.Net.FrameBurst > 0 && c.Net.FrameBurst < c.Net.FrameRate {
		// A burst below the sustained rate would starve the bucket between
		// refills and throttle a client that never exceeds the rate.
		errs = append(errs, fmt.Errorf("net.frame_burst %d: must be at least net.frame_rate %d",
			c.Net.FrameBurst, c.Net.FrameRate))
	}
	if c.Net.MaxPendingBytes <= 0 {
		errs = append(errs, errors.New("net.max_pending_bytes: must be positive"))
	} else if c.Net.MaxPendingBytes < minPendingFrameBytes {
		errs = append(errs, fmt.Errorf("net.max_pending_bytes %d: must be at least %d (the total wire length of the biggest legal frame)",
			c.Net.MaxPendingBytes, minPendingFrameBytes))
	}
	if c.Net.WriteQueue < 0 {
		errs = append(errs, errors.New("net.write_queue: must not be negative"))
	}
	return errs
}

// Level returns the configured slog level.
func (c Config) Level() slog.Level {
	lvl, _ := parseLevel(c.Log.Level) // validated in Validate
	return lvl
}

func parseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(s) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	}
	return 0, fmt.Errorf("log.level %q: want debug, info, warn or error", s)
}

// applyEnv walks the config struct and sets every leaf carrying an `env` tag
// from GOATHENA_<tag> when that variable is present.
func applyEnv(v any, lookup func(string) (string, bool)) error {
	rv := reflect.ValueOf(v).Elem()
	return walkEnv(rv, lookup)
}

func walkEnv(rv reflect.Value, lookup func(string) (string, bool)) error {
	rt := rv.Type()
	for i := 0; i < rt.NumField(); i++ {
		field := rt.Field(i)
		fv := rv.Field(i)
		if !field.IsExported() {
			continue
		}
		if tag := field.Tag.Get("env"); tag != "" {
			name := EnvPrefix + "_" + tag
			raw, ok := lookup(name)
			if !ok {
				continue
			}
			if err := setLeaf(fv, raw, name); err != nil {
				return err
			}
			continue
		}
		if fv.Kind() == reflect.Struct {
			if err := walkEnv(fv, lookup); err != nil {
				return err
			}
		}
	}
	return nil
}

// setTextSlice hands a struct-slice leaf (CharServers) its raw text so the
// type's own Unmarshaler parses it; handled reports whether the leaf took
// that path, so setLeaf can fall through to the kind switch otherwise. The
// variable name wraps the parse error here because the Unmarshaler only sees
// the value, never the variable that carried it.
func setTextSlice(fv reflect.Value, raw, name string) (handled bool, err error) {
	if fv.Kind() != reflect.Slice || fv.Type().Elem().Kind() != reflect.Struct {
		return false, nil
	}
	u, ok := fv.Addr().Interface().(encoding.TextUnmarshaler)
	if !ok {
		return false, nil
	}
	if err := u.UnmarshalText([]byte(raw)); err != nil {
		return true, fmt.Errorf("%s: %w", name, err)
	}
	return true, nil
}

// setIntLeaf fills a signed int leaf: time.Duration accepts "5m" text, every
// other signed kind parses plain decimal.
func setIntLeaf(fv reflect.Value, raw, name string) error {
	if fv.Type() == durationType {
		d, err := time.ParseDuration(raw)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		fv.SetInt(int64(d))
		return nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	fv.SetInt(n)
	return nil
}

func setLeaf(fv reflect.Value, raw, name string) error {
	// A leaf that parses its own text (CharServers) gets the raw value with
	// the variable name wrapped around its error, before the kind switch:
	// the slice branch below only handles string slices.
	if handled, err := setTextSlice(fv, raw, name); handled {
		return err
	}
	switch fv.Kind() {
	case reflect.String:
		fv.SetString(raw)
	case reflect.Bool:
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		fv.SetBool(b)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return setIntLeaf(fv, raw, name)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		// The game data ids and coordinates are unsigned, so their env
		// overrides parse the same decimal text into a uint.
		n, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		fv.SetUint(n)
	case reflect.Slice:
		// A comma-separated list, for the string slices the config carries.
		// An empty value is an explicitly empty list.
		if fv.Type().Elem().Kind() != reflect.String {
			return fmt.Errorf("%s: unsupported slice element %s", name, fv.Type().Elem())
		}
		if raw == "" {
			fv.Set(fv.Slice(0, 0))
			return nil
		}
		parts := strings.Split(raw, ",")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		fv.Set(reflect.ValueOf(parts))
	default:
		return fmt.Errorf("%s: unsupported kind %s", name, fv.Kind())
	}
	return nil
}
