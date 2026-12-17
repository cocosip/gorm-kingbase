package kingbase

import (
	"database/sql/driver"
	"errors"
	"strings"
	"testing"

	kdriver "github.com/cocosip/go-kingbase"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// The tests below pin the startup contract: how a configuration is turned into
// the driver's configuration, and what initialization learns about the server
// with and without an internal pool.

func TestModeAndVersionAccessors(t *testing.T) {
	cfg := offlineConfig()
	cfg.ServerVersion = "KingbaseES V009R001C010"
	_, dialector := openOffline(t, cfg)

	if dialector.ModeVerified() {
		t.Fatal("ModeVerified reported a verified mode for a declared one")
	}
	if got := dialector.ServerVersion(); got != cfg.ServerVersion {
		t.Fatalf("ServerVersion() = %q, want %q", got, cfg.ServerVersion)
	}
}

func TestConfigValidateRejectsNilConfig(t *testing.T) {
	var cfg *Config
	err := cfg.validate()
	if err == nil || !strings.Contains(err.Error(), "Config is nil") {
		t.Fatalf("validate(nil) = %v, want a nil-config error", err)
	}
}

func TestDriverConfigClonesStructuredConfig(t *testing.T) {
	original := &kdriver.Config{
		Hosts:             []string{"primary"},
		Ports:             []int{5432},
		CompatibilityMode: kdriver.ModeOracle,
	}
	cfg := Config{DriverConfig: original, Mode: kdriver.ModeMySQL}

	got, err := cfg.driverConfig()
	if err != nil {
		t.Fatalf("driverConfig: %v", err)
	}
	if got.CompatibilityMode != kdriver.ModeMySQL {
		t.Fatalf("mode = %s, want the configured override", got.CompatibilityMode)
	}
	if original.CompatibilityMode != kdriver.ModeOracle {
		t.Fatalf("driverConfig changed the caller's mode to %s", original.CompatibilityMode)
	}

	got.Hosts[0], got.Ports[0] = "changed", 1
	if original.Hosts[0] != "primary" || original.Ports[0] != 5432 {
		t.Fatalf("driverConfig shared the caller's endpoint slices: %v %v", original.Hosts, original.Ports)
	}

	cfg.Mode = kdriver.ModeAuto
	got, err = cfg.driverConfig()
	if err != nil {
		t.Fatalf("driverConfig: %v", err)
	}
	if got.CompatibilityMode != kdriver.ModeOracle {
		t.Fatalf("mode = %s, want the declared mode kept when no override is set", got.CompatibilityMode)
	}
}

func TestDriverConfigParsesDSN(t *testing.T) {
	cfg := Config{DSN: "host=db.example.com port=5433 compatibilityMode=pg", Mode: kdriver.ModeSQLServer}
	got, err := cfg.driverConfig()
	if err != nil {
		t.Fatalf("driverConfig: %v", err)
	}
	if got.Host != "db.example.com" || got.Port != 5433 {
		t.Fatalf("endpoint = %s:%d, want the parsed DSN", got.Host, got.Port)
	}
	if got.CompatibilityMode != kdriver.ModeSQLServer {
		t.Fatalf("mode = %s, want the configured override", got.CompatibilityMode)
	}

	for _, key := range []string{"compatibilityMode", "compatibility_mode"} {
		cfg := Config{DSN: "host=db.example.com " + key + "=pg"}
		got, err := cfg.driverConfig()
		if err != nil {
			t.Fatalf("driverConfig with %s: %v", key, err)
		}
		if got.CompatibilityMode != kdriver.ModePG {
			t.Errorf("mode with %s = %s, want pg", key, got.CompatibilityMode)
		}
	}

	cfg = Config{DSN: "host=db.example.com"}
	got, err = cfg.driverConfig()
	if err != nil {
		t.Fatalf("driverConfig: %v", err)
	}
	if got.CompatibilityMode != kdriver.ModeAuto {
		t.Fatalf("mode = %s, want auto when nothing overrides the DSN", got.CompatibilityMode)
	}

	invalid := Config{DSN: "host=db.example.com unknown_parameter=1"}
	if _, err := invalid.driverConfig(); err == nil {
		t.Fatal("driverConfig accepted an unknown DSN parameter")
	}
}

func TestReadServerInfoUsesConfiguredVersion(t *testing.T) {
	dialector := &Dialector{Config: &Config{ServerVersion: "12.1"}}

	info, err := dialector.readServerInfo(stubConnPool{}, false)
	if err != nil {
		t.Fatalf("readServerInfo: %v", err)
	}
	if info.version.raw != "12.1" {
		t.Fatalf("raw = %q, want the configured version", info.version.raw)
	}
	if info.version.release != "" {
		t.Fatalf("release = %q, want none without a version() report", info.version.release)
	}
}

func TestReadServerInfoSkipsVersionQuery(t *testing.T) {
	dialector := &Dialector{Config: &Config{SkipInitializeWithVersion: true}}

	info, err := dialector.readServerInfo(stubConnPool{}, false)
	if err != nil {
		t.Fatalf("readServerInfo: %v", err)
	}
	if info.version.raw != "" || info.version.release != "" {
		t.Fatalf("version = %+v, want none when the read is skipped", info.version)
	}
}

func TestServerInfoFromMetadataHonoursSkipVersion(t *testing.T) {
	md := kdriver.ServerMetadata{
		Mode:          kdriver.ModeOracle,
		ModeVerified:  true,
		ServerVersion: "12.1",
		Release:       "KingbaseES V009R001C010",
	}

	info := serverInfoFromMetadata(md, false)
	if info.mode != kdriver.ModeOracle || !info.modeVerified {
		t.Fatalf("mode = %s/%v, want oracle/true", info.mode, info.modeVerified)
	}
	if info.version.raw != "12.1" || info.version.release != "KingbaseES V009R001C010" {
		t.Fatalf("version = %+v, want the metadata version", info.version)
	}

	skipped := serverInfoFromMetadata(md, true)
	if skipped.mode != kdriver.ModeOracle || !skipped.modeVerified {
		t.Fatalf("skipped mode = %s/%v, want oracle/true", skipped.mode, skipped.modeVerified)
	}
	if skipped.version.raw != "" || skipped.version.release != "" {
		t.Fatalf("skipped version = %+v, want none", skipped.version)
	}
}

func TestReadServerInfoQueriesVersion(t *testing.T) {
	const report = "KingbaseES V009R001C010 on x86_64"
	pool := &scriptedPool{answers: []scriptedAnswer{{
		match:   "SELECT version()",
		columns: []scriptedColumn{{name: "version", typeName: "text"}},
		rows:    [][]driver.Value{{report}},
	}}}
	dialector := &Dialector{Config: &Config{}}

	info, err := dialector.readServerInfo(scriptedDB(t, pool), false)
	if err != nil {
		t.Fatalf("readServerInfo: %v", err)
	}
	if info.version.raw != report || info.version.release != report {
		t.Fatalf("version = %+v, want the queried report in both fields", info.version)
	}
}

func TestReadServerInfoPropagatesVersionError(t *testing.T) {
	pool := &scriptedPool{answers: []scriptedAnswer{{
		match: "SELECT version()",
		err:   errors.New("no version"),
	}}}
	dialector := &Dialector{Config: &Config{}}

	_, err := dialector.readServerInfo(scriptedDB(t, pool), false)
	if err == nil || !strings.Contains(err.Error(), "read server version") {
		t.Fatalf("error = %v, want a wrapped version-read error", err)
	}
}

func TestReadServerInfoRejectsNonSQLInternalPool(t *testing.T) {
	dialector := &Dialector{Config: &Config{}}

	_, err := dialector.readServerInfo(stubConnPool{}, true)
	if err == nil || !strings.Contains(err.Error(), "not *sql.DB") {
		t.Fatalf("error = %v, want an internal-pool type error", err)
	}
}

func TestReadServerInfoRejectsForeignConnection(t *testing.T) {
	pool := &scriptedPool{}
	dialector := &Dialector{Config: &Config{}}

	_, err := dialector.readServerInfo(scriptedDB(t, pool), true)
	if err == nil || !strings.Contains(err.Error(), "read connection metadata") {
		t.Fatalf("error = %v, want a wrapped metadata error", err)
	}
}

// TestInitializeOwnedPoolClosesOnFailure covers the DSN path end to end: the
// dialector opens its own pool, cannot read the connection metadata, and must
// close that pool instead of leaking it. The DSN points at a loopback port with
// no listener, so the dial is refused at once and no server is involved.
func TestInitializeOwnedPoolClosesOnFailure(t *testing.T) {
	cfg := Config{DSN: "host=127.0.0.1 port=1 user=x dbname=y sslmode=disable connect_timeout=1"}
	db, err := gorm.Open(&Dialector{Config: &cfg}, &gorm.Config{
		Logger:               logger.Discard,
		DisableAutomaticPing: true,
	})
	if err == nil {
		t.Fatal("gorm.Open succeeded although no server listens on the configured endpoint")
	}

	// The pool this dialector opened is never attached: gorm closes whatever
	// db.ConnPool reports after a failed Initialize, and the dialector already
	// closed its own pool on the failure path.
	if db != nil && db.ConnPool != nil {
		t.Fatalf("failed open attached a pool of type %T", db.ConnPool)
	}
}

func TestInitializeRejectsInvalidDriverConfig(t *testing.T) {
	// A programmatic configuration is validated the same way a DSN is, so an
	// impossible value fails at Open instead of reaching the wire.
	cfg := Config{DriverConfig: &kdriver.Config{ConnectTimeout: -1}}
	_, err := gorm.Open(&Dialector{Config: &cfg}, &gorm.Config{
		Logger:               logger.Discard,
		DisableAutomaticPing: true,
	})
	if err == nil || !strings.Contains(err.Error(), "connect_timeout") {
		t.Fatalf("error = %v, want the driver's validation error", err)
	}
}

func TestInitializeRejectsNegativeDatetimePrecision(t *testing.T) {
	precision := -1
	cfg := offlineConfig()
	cfg.DefaultDatetimePrecision = &precision

	_, err := gorm.Open(&Dialector{Config: &cfg}, &gorm.Config{
		Logger:               logger.Discard,
		DisableAutomaticPing: true,
	})
	if err == nil || !strings.Contains(err.Error(), "DefaultDatetimePrecision") {
		t.Fatalf("error = %v, want a precision validation error", err)
	}
}
