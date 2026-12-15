package kingbase

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	kdriver "github.com/cocosip/go-kingbase"
	"gorm.io/gorm"
	"gorm.io/gorm/callbacks"
	"gorm.io/gorm/schema"
)

// DriverName is the name this dialector reports to GORM.
const DriverName = "kingbase"

// Config configures the dialector. Exactly one of DSN, DriverConfig or Conn
// must be set.
type Config struct {
	// DSN is the driver's own DSN: key=value pairs or a URL. Unknown parameters
	// are rejected by the driver.
	DSN string
	// DriverConfig is the structured alternative to DSN. It is copied, never
	// serialized back to a DSN.
	DriverConfig *kdriver.Config
	// Conn is an existing pool. It is never closed or modified by this
	// dialector, and requires a concrete Mode.
	Conn gorm.ConnPool

	// Mode overrides the DSN/DriverConfig compatibility mode. The zero value
	// (kdriver.ModeAuto) means "not set": let the driver discover the mode from
	// the server, and fail at connect when the server reports no evidence.
	Mode kdriver.CompatibilityMode

	// DefaultStringSize is the column length used for strings without a size
	// tag. Zero means the mode's long-text type.
	DefaultStringSize uint
	// DefaultDatetimePrecision overrides the timestamp fractional precision
	// (default: microseconds).
	DefaultDatetimePrecision *int
	// DisableDatetimePrecision emits timestamp types without a precision.
	DisableDatetimePrecision bool

	// WithoutReturning drops RETURNING from the create clauses, for a proxy that
	// rejects it. A generated key cannot be read back without RETURNING: supply
	// the key yourself, or enable the driver's get_last_insert_id, which recovers
	// one generated key per statement in every mode (batch inserts are rejected).
	WithoutReturning bool

	// SkipInitializeWithVersion skips version recording. It never skips mode
	// resolution.
	SkipInitializeWithVersion bool
	// ServerVersion supplies the version for an external Conn and avoids the
	// version query.
	ServerVersion string

	// Fixed by Initialize.
	mode         kdriver.CompatibilityMode
	modeVerified bool
	version      serverVersion
	nowFuncSet   bool
}

// Dialector is the GORM dialector for KingbaseES.
type Dialector struct {
	Config *Config
	// profile is the effective mode's SQL behaviour, fixed by Initialize.
	profile modeProfile
}

// Open creates a dialector from a DSN. It performs no networking.
func Open(dsn string) gorm.Dialector {
	return &Dialector{Config: &Config{DSN: dsn}}
}

// New creates a dialector from a configuration. It performs no networking.
func New(config Config) gorm.Dialector {
	return &Dialector{Config: &config}
}

// Name implements gorm.Dialector.
func (d *Dialector) Name() string { return DriverName }

// Apply implements the optional gorm config hook. It runs before GORM installs
// its own defaults, which is the only moment a caller-supplied value can be
// told apart from a default.
func (d *Dialector) Apply(config *gorm.Config) error {
	d.Config.nowFuncSet = config.NowFunc != nil
	if config.NamingStrategy == nil {
		// KingbaseES on PG wire truncates identifiers at 63 bytes. Truncating
		// first keeps names stable and collision-free instead of letting the
		// server cut them silently.
		config.NamingStrategy = schema.NamingStrategy{IdentifierMaxLength: 63}
	}
	return nil
}

// Initialize implements gorm.Dialector.
func (d *Dialector) Initialize(db *gorm.DB) error {
	if err := d.Config.validate(); err != nil {
		return err
	}

	pool := d.Config.Conn
	var owned *sql.DB
	if pool == nil {
		cfg, err := d.Config.driverConfig()
		if err != nil {
			return err
		}
		connector, err := kdriver.NewConnector(cfg)
		if err != nil {
			return err
		}
		owned = sql.OpenDB(connector)
		pool = owned
	}

	fail := func(err error) error {
		if owned != nil {
			_ = owned.Close()
		}
		return err
	}

	info, err := d.readServerInfo(pool, owned != nil)
	if err != nil {
		return fail(err)
	}

	profile, err := resolveProfile(info.mode)
	if err != nil {
		return fail(err)
	}

	d.Config.mode = info.mode
	d.Config.modeVerified = info.modeVerified
	d.Config.version = info.version
	d.profile = profile

	if !d.Config.nowFuncSet {
		precision := profile.nowPrecision
		db.NowFunc = func() time.Time {
			return time.Now().Local().Truncate(precision)
		}
	}

	createClauses := []string{"INSERT", "VALUES", "ON CONFLICT"}
	if !d.Config.WithoutReturning {
		createClauses = append(createClauses, "RETURNING")
	}
	callbacks.RegisterDefaultCallbacks(db, &callbacks.Config{CreateClauses: createClauses})

	// Attached last: on failure above, db.ConnPool stays nil, so gorm.Open
	// cannot close a pool this dialector does not own.
	db.ConnPool = pool
	return nil
}

// Mode returns the effective compatibility mode. It is meaningful after a
// successful gorm.Open.
func (d *Dialector) Mode() kdriver.CompatibilityMode { return d.Config.mode }

// ModeVerified reports whether a validated server report established the mode.
func (d *Dialector) ModeVerified() bool { return d.Config.modeVerified }

// ServerVersion returns the raw server version recorded at initialization, or
// an empty string when it was not read.
func (d *Dialector) ServerVersion() string { return d.Config.version.raw }

func (c *Config) validate() error {
	switch {
	case c == nil:
		return errors.New("kingbase: Config is nil")
	case c.DSN != "" && c.DriverConfig != nil:
		return errors.New("kingbase: DSN and DriverConfig are mutually exclusive")
	case c.Conn != nil && (c.DSN != "" || c.DriverConfig != nil):
		return errors.New("kingbase: Conn cannot be combined with DSN or DriverConfig")
	case c.DSN == "" && c.DriverConfig == nil && c.Conn == nil:
		return errors.New("kingbase: one of DSN, DriverConfig or Conn is required")
	case c.Conn != nil && c.Mode == kdriver.ModeAuto:
		return errors.New("kingbase: Mode must be concrete when an external Conn is used")
	case c.DefaultDatetimePrecision != nil && *c.DefaultDatetimePrecision < 0:
		// A negative precision would render "timestamptz(-1)", which the server
		// rejects; the type must never be spelled without a valid precision.
		return errors.New("kingbase: DefaultDatetimePrecision must not be negative")
	}
	return nil
}

func (c *Config) driverConfig() (*kdriver.Config, error) {
	if c.DriverConfig != nil {
		clone := *c.DriverConfig
		clone.Hosts = append([]string(nil), c.DriverConfig.Hosts...)
		clone.Ports = append([]int(nil), c.DriverConfig.Ports...)
		if c.Mode != kdriver.ModeAuto {
			clone.CompatibilityMode = c.Mode
		}
		return &clone, nil
	}

	cfg, err := kdriver.ParseConfig(c.DSN)
	if err != nil {
		return nil, err
	}
	if c.Mode != kdriver.ModeAuto {
		cfg.CompatibilityMode = c.Mode
	}
	return cfg, nil
}

// serverInfo is what initialization learns about the server before any GORM
// statement runs.
type serverInfo struct {
	mode         kdriver.CompatibilityMode
	modeVerified bool
	version      serverVersion
}

// readServerInfo reads mode and version from the driver's per-connection
// diagnostics for an internal pool, so initialization issues no probe SQL of
// its own. An external pool cannot be asked for driver metadata, so it needs a
// declared mode and a version from configuration or one query.
func (d *Dialector) readServerInfo(pool gorm.ConnPool, internal bool) (serverInfo, error) {
	if !internal {
		info := serverInfo{mode: d.Config.Mode}
		if d.Config.ServerVersion != "" {
			info.version = newServerVersion(d.Config.ServerVersion, "")
			return info, nil
		}
		if d.Config.SkipInitializeWithVersion {
			return info, nil
		}
		var raw string
		if err := pool.QueryRowContext(context.Background(), "SELECT version()").Scan(&raw); err != nil {
			return serverInfo{}, fmt.Errorf("kingbase: read server version: %w", err)
		}
		info.version = newServerVersion(raw, raw)
		return info, nil
	}

	sqlDB, ok := pool.(*sql.DB)
	if !ok {
		return serverInfo{}, errors.New("kingbase: internal pool is not *sql.DB")
	}

	ctx := context.Background()
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return serverInfo{}, err
	}
	defer func() { _ = conn.Close() }()

	md, err := kdriver.ConnectionMetadata(conn)
	if err != nil {
		return serverInfo{}, fmt.Errorf("kingbase: read connection metadata: %w", err)
	}

	return serverInfoFromMetadata(md, d.Config.SkipInitializeWithVersion), nil
}

// serverInfoFromMetadata keeps the mode answer always (SQL generation depends on
// it) and records the version only when SkipInitializeWithVersion is not set.
func serverInfoFromMetadata(md kdriver.ServerMetadata, skipVersion bool) serverInfo {
	info := serverInfo{mode: md.Mode, modeVerified: md.ModeVerified}
	if !skipVersion {
		info.version = newServerVersion(md.ServerVersion, md.Release)
	}
	return info
}
