package config

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	clearEnv(t)
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Role != RoleAll {
		t.Fatalf("role = %q, want %q", cfg.Role, RoleAll)
	}
	if cfg.Listen.Login != ":6900" || cfg.Listen.Char != ":6121" || cfg.Listen.Map != ":5121" {
		t.Fatalf("listen = %+v, want default ports", cfg.Listen)
	}
	if got := cfg.Level(); got != slog.LevelInfo {
		t.Fatalf("level = %v, want info", got)
	}
}

func TestLoadFileThenEnvOverrides(t *testing.T) {
	clearEnv(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	body := "role: login\nlog:\n  level: warn\nhttp:\n  addr: \":9090\"\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvPrefix+"_HTTP_ADDR", ":7070")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Role != RoleLogin {
		t.Fatalf("role = %q, want login", cfg.Role)
	}
	if cfg.HTTP.Addr != ":7070" {
		t.Fatalf("http.addr = %q, want env override :7070", cfg.HTTP.Addr)
	}
	if got := cfg.Level(); got != slog.LevelWarn {
		t.Fatalf("level = %v, want warn", got)
	}
}

func TestLoadMissingFile(t *testing.T) {
	clearEnv(t)
	if _, err := Load(filepath.Join(t.TempDir(), "absent.yaml")); err == nil {
		t.Fatal("Load: want error for a missing config file, got nil")
	}
}

func TestValidateRejectsBadValues(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{"role", func(c *Config) { c.Role = "gateway" }, "role"},
		{"level", func(c *Config) { c.Log.Level = "loud" }, "log.level"},
		{"format", func(c *Config) { c.Log.Format = "xml" }, "log.format"},
		{"http addr", func(c *Config) { c.HTTP.Addr = "" }, "http.addr"},
		{
			name: "telemetry service name",
			mutate: func(c *Config) {
				c.Telemetry.OTLPEndpoint = "collector:4317"
				c.Telemetry.ServiceName = ""
			},
			want: "telemetry.service_name",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Default()
			tt.mutate(&cfg)
			err := cfg.Validate()
			if err == nil {
				t.Fatalf("Validate: want error mentioning %q, got nil", tt.want)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Validate error = %q, want mention of %q", err, tt.want)
			}
		})
	}
}

func TestApplyEnvRejectsBadBool(t *testing.T) {
	cfg := Default()
	err := applyEnv(&cfg, func(name string) (string, bool) {
		if name == EnvPrefix+"_TELEMETRY_INSECURE" {
			return "maybe", true
		}
		return "", false
	})
	if err == nil {
		t.Fatal("applyEnv: want error for a non-bool boolean field, got nil")
	}
}

func TestApplyEnvReadsDuration(t *testing.T) {
	cfg := Default()
	err := applyEnv(&cfg, func(name string) (string, bool) {
		if name == EnvPrefix+"_AUTH_SESSION_TTL" {
			return "90s", true
		}
		return "", false
	})
	if err != nil {
		t.Fatalf("applyEnv: %v", err)
	}
	if cfg.Auth.SessionTTL != 90*time.Second {
		t.Fatalf("session ttl = %v, want 90s", cfg.Auth.SessionTTL)
	}
}

func TestValidateRejectsBadZoneAndServers(t *testing.T) {
	cfg := Default()
	cfg.Auth.CharServers = []Server{{Name: "char", IP: "not-an-ip", Port: 6121}}
	cfg.Zone.Maps = map[string]Server{"prontera": {IP: "10.0.0.7"}}
	cfg.Auth.SessionTTL = 0

	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate: want errors, got nil")
	}
	for _, want := range []string{"auth.char_servers[0].ip", "zone.maps[\"prontera\"].port", "auth.session_ttl"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("Validate error = %q, want mention of %q", err, want)
		}
	}
}

func TestValidateMapSection(t *testing.T) {
	cfg := Default()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("an empty map section must be valid: %v", err)
	}

	cfg.Map.Maps = []string{"prontera", ""}
	cfg.Map.SpawnX = 156
	err := cfg.Validate()
	if err == nil {
		t.Fatal("Validate: want errors, got nil")
	}
	for _, want := range []string{"map.maps[1]", "map.spawn_x and map.spawn_y"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("Validate error = %q, want mention of %q", err, want)
		}
	}

	cfg.Map.SpawnY = 191
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "map.maps[1]") {
		t.Fatalf("Validate error = %q, want only the empty map name", err)
	}
}

func TestLoadReadsTheMapSection(t *testing.T) {
	clearEnv(t)
	path := filepath.Join(t.TempDir(), "config.yaml")
	body := "role: map\nmap:\n  maps: [prontera, izlude]\n  map_cache: /data/map_cache.dat\n  spawn_map: prontera\n  spawn_x: 156\n  spawn_y: 191\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.Map.Maps) != 2 || cfg.Map.Maps[0] != "prontera" || cfg.Map.Maps[1] != "izlude" {
		t.Fatalf("map.maps = %v", cfg.Map.Maps)
	}
	if cfg.Map.Cache != "/data/map_cache.dat" || cfg.Map.SpawnMap != "prontera" {
		t.Fatalf("map = %+v", cfg.Map)
	}
	if cfg.Map.SpawnX != 156 || cfg.Map.SpawnY != 191 {
		t.Fatalf("spawn = %d,%d", cfg.Map.SpawnX, cfg.Map.SpawnY)
	}
	if cfg.Role != RoleMap {
		t.Fatalf("role = %q", cfg.Role)
	}
}

// clearEnv drops every GOATHENA_* variable the config reads so tests are not
// steered by the developer's shell.
func clearEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"ROLE", "LOG_LEVEL", "LOG_FORMAT", "HTTP_ADDR",
		"TELEMETRY_SERVICE_NAME", "TELEMETRY_OTLP_ENDPOINT", "TELEMETRY_INSECURE",
		"DATABASE_DSN", "LISTEN_LOGIN", "LISTEN_CHAR", "LISTEN_MAP",
		"MAP_CACHE", "MAP_SPAWN_MAP",
		"VALKEY_ADDR", "VALKEY_PASSWORD",
		"AUTH_MD5_PASSWORDS", "AUTH_IP_BAN", "AUTH_SESSION_TTL",
	} {
		t.Setenv(EnvPrefix+"_"+name, "")
		_ = os.Unsetenv(EnvPrefix + "_" + name)
	}
}

// TestApplyEnvReadsUnsignedFields covers the uint16 overrides the character
// start point uses: GOATHENA_CHAR_START_X=200 must parse, not report an
// unsupported kind (which failed the container boot).
func TestApplyEnvReadsUnsignedFields(t *testing.T) {
	cfg := Default()
	err := applyEnv(&cfg, func(name string) (string, bool) {
		switch name {
		case EnvPrefix + "_CHAR_START_X":
			return "200", true
		case EnvPrefix + "_CHAR_START_Y":
			return "201", true
		}
		return "", false
	})
	if err != nil {
		t.Fatalf("applyEnv: %v", err)
	}
	if cfg.Char.StartX != 200 || cfg.Char.StartY != 201 {
		t.Fatalf("start point = %d,%d, want 200,201", cfg.Char.StartX, cfg.Char.StartY)
	}
}

// TestApplyEnvReadsTheMapList covers GOATHENA_MAP_MAPS: the two-shard compose
// stack gives each map process its own comma-separated set, and an empty value
// must mean "no maps", not "leave the file's list in place".
func TestApplyEnvReadsTheMapList(t *testing.T) {
	cfg := Default()
	cfg.Map.Maps = []string{"prontera", "prt_fild08"}
	env := func(value string) func(string) (string, bool) {
		return func(name string) (string, bool) {
			if name == EnvPrefix+"_MAP_MAPS" {
				return value, true
			}
			return "", false
		}
	}
	if err := applyEnv(&cfg, env("prt_fild08")); err != nil {
		t.Fatalf("applyEnv: %v", err)
	}
	if len(cfg.Map.Maps) != 1 || cfg.Map.Maps[0] != "prt_fild08" {
		t.Fatalf("maps = %v, want [prt_fild08]", cfg.Map.Maps)
	}
	if err := applyEnv(&cfg, env(" prontera , prt_fild08 ")); err != nil {
		t.Fatalf("applyEnv: %v", err)
	}
	if len(cfg.Map.Maps) != 2 || cfg.Map.Maps[0] != "prontera" || cfg.Map.Maps[1] != "prt_fild08" {
		t.Fatalf("maps = %v, want [prontera prt_fild08]", cfg.Map.Maps)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate after the list override: %v", err)
	}
}

// TestParseStartItems pins char_athena.conf's start_items format
// (`<id>,<amount>,<equip>`, colon-separated).
func TestParseStartItems(t *testing.T) {
	got, err := ParseStartItems("1201,1,2:2301,1,16")
	if err != nil {
		t.Fatalf("ParseStartItems: %v", err)
	}
	want := []StartItem{{ItemID: 1201, Amount: 1, Equip: 2}, {ItemID: 2301, Amount: 1, Equip: 16}}
	if len(got) != len(want) {
		t.Fatalf("parsed %d rows, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("row %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if rows, err := ParseStartItems(""); err != nil || rows != nil {
		t.Fatalf("empty spec = %+v (err %v), want nil", rows, err)
	}
	for _, bad := range []string{"1201", "1201,0,0", "0,1,0", "1201,1", "a,1,2"} {
		if _, err := ParseStartItems(bad); err == nil {
			t.Errorf("ParseStartItems(%q) succeeded, want an error", bad)
		}
	}
}
