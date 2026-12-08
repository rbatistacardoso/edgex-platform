// Package export writes EdgeX readings to PostgreSQL/TimescaleDB with a configurable INSERT.
//
// The table layout is not known in code: the operator gives the INSERT statement and the
// ordered list of reading fields that fill its $1..$N placeholders (see Fields).
package export

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/edgexfoundry/app-functions-sdk-go/v4/pkg/interfaces"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/common"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/dtos"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Config is the TimescaleExport section of the service configuration.
type Config struct {
	Host           string
	Port           string
	Database       string
	SSLMode        string // disable | require | verify-full ...
	SecretName     string // InsecureSecrets / secret store entry holding username and password
	ConnectTimeout string // e.g. "5s"
	InsertSQL      string // statement with $1..$N placeholders, run once per reading
	Columns        string // comma-separated field names filling $1..$N, in order (see Fields)
	DeviceNames    string // optional comma-separated filter; empty = every device
	ResourceNames  string // optional comma-separated filter; empty = every resource
}

// ServiceConfig wraps Config so the SDK can load and update the custom section.
type ServiceConfig struct {
	TimescaleExport Config
}

// UpdateFromRaw implements interfaces.UpdatableConfig.
func (c *ServiceConfig) UpdateFromRaw(rawConfig any) bool {
	cfg, ok := rawConfig.(*ServiceConfig)
	if !ok {
		return false
	}
	*c = *cfg
	return true
}

// Site identifies the gateway; it fills the plant, area and ipc fields.
type Site struct{ Plant, Area, IPC string }

// Fields are the reading values a column can take. Numeric and boolean fields are NULL when the
// reading is not of that kind, so one table can hold every value type.
var Fields = map[string]func(site Site, e dtos.Event, r dtos.BaseReading) any{
	"time":         func(_ Site, e dtos.Event, r dtos.BaseReading) any { return readingTime(e, r) },
	"plant":        func(s Site, _ dtos.Event, _ dtos.BaseReading) any { return s.Plant },
	"area":         func(s Site, _ dtos.Event, _ dtos.BaseReading) any { return s.Area },
	"ipc":          func(s Site, _ dtos.Event, _ dtos.BaseReading) any { return s.IPC },
	"device":       func(_ Site, _ dtos.Event, r dtos.BaseReading) any { return r.DeviceName },
	"profile":      func(_ Site, _ dtos.Event, r dtos.BaseReading) any { return r.ProfileName },
	"source":       func(_ Site, e dtos.Event, _ dtos.BaseReading) any { return e.SourceName },
	"resource":     func(_ Site, _ dtos.Event, r dtos.BaseReading) any { return r.ResourceName },
	"value_type":   func(_ Site, _ dtos.Event, r dtos.BaseReading) any { return r.ValueType },
	"value_text":   func(_ Site, _ dtos.Event, r dtos.BaseReading) any { return text(r) },
	"value_number": func(_ Site, _ dtos.Event, r dtos.BaseReading) any { return number(r) },
	"value_bool":   func(_ Site, _ dtos.Event, r dtos.BaseReading) any { return boolean(r) },
	"units":        func(_ Site, _ dtos.Event, r dtos.BaseReading) any { return r.Units },
	"event_id":     func(_ Site, e dtos.Event, _ dtos.BaseReading) any { return e.Id },
	"reading_id":   func(_ Site, _ dtos.Event, r dtos.BaseReading) any { return r.Id },
	"tags":         func(_ Site, e dtos.Event, r dtos.BaseReading) any { return tags(e, r) },
}

var placeholderRE = regexp.MustCompile(`\$(\d+)`)

// ParseColumns validates the column list against the fields and the INSERT placeholders.
func ParseColumns(cfg Config) ([]string, error) {
	if strings.TrimSpace(cfg.InsertSQL) == "" {
		return nil, errors.New("TimescaleExport.InsertSQL is empty")
	}
	cols := splitList(cfg.Columns)
	if len(cols) == 0 {
		return nil, errors.New("TimescaleExport.Columns is empty")
	}
	for _, c := range cols {
		if _, ok := Fields[c]; !ok {
			return nil, fmt.Errorf("TimescaleExport.Columns: unknown field %q (valid: %s)", c, fieldNames())
		}
	}
	seen := make(map[int]bool, len(cols))
	for _, m := range placeholderRE.FindAllStringSubmatch(cfg.InsertSQL, -1) {
		n, err := strconv.Atoi(m[1])
		if err != nil || n < 1 {
			return nil, fmt.Errorf("TimescaleExport.InsertSQL contains invalid placeholder $%s", m[1])
		}
		if n > len(cols) {
			return nil, fmt.Errorf("TimescaleExport.InsertSQL references $%d but Columns lists %d fields", n, len(cols))
		}
		seen[n] = true
	}
	for i := 1; i <= len(cols); i++ {
		if !seen[i] {
			return nil, fmt.Errorf("TimescaleExport.InsertSQL is missing placeholder $%d (Columns lists %d fields)", i, len(cols))
		}
	}
	return cols, nil
}

// Rows turns an event into one argument list per reading. Binary readings are skipped.
func Rows(site Site, cols []string, e dtos.Event) [][]any {
	rows := make([][]any, 0, len(e.Readings))
	for _, r := range e.Readings {
		if r.ValueType == common.ValueTypeBinary {
			continue
		}
		args := make([]any, len(cols))
		for i, c := range cols {
			args[i] = Fields[c](site, e, r)
		}
		rows = append(rows, args)
	}
	return rows
}

// Credentials returns the database username and password.
type Credentials func() (user, password string, err error)

// Exporter is the pipeline function. It connects lazily, so the service starts (and keeps
// storing data for retry) even while the database is unreachable.
type Exporter struct {
	cfg   Config
	cols  []string
	site  Site
	creds Credentials

	mu   sync.Mutex
	pool *pgxpool.Pool
}

// New validates the configuration and returns an Exporter.
func New(cfg Config, site Site, creds Credentials) (*Exporter, error) {
	if strings.TrimSpace(cfg.Host) == "" {
		return nil, errors.New("TimescaleExport.Host is empty")
	}
	port, err := strconv.Atoi(strings.TrimSpace(cfg.Port))
	if err != nil || port <= 0 || port > 65535 {
		return nil, fmt.Errorf("TimescaleExport.Port %q is not a valid port (1-65535)", cfg.Port)
	}
	if strings.TrimSpace(cfg.Database) == "" {
		return nil, errors.New("TimescaleExport.Database is empty")
	}
	if strings.TrimSpace(cfg.SecretName) == "" {
		return nil, errors.New("TimescaleExport.SecretName is empty")
	}
	if strings.TrimSpace(cfg.ConnectTimeout) != "" {
		if d, err := time.ParseDuration(cfg.ConnectTimeout); err != nil || d <= 0 {
			return nil, fmt.Errorf("TimescaleExport.ConnectTimeout %q is not a positive duration", cfg.ConnectTimeout)
		}
	}
	cols, err := ParseColumns(cfg)
	if err != nil {
		return nil, err
	}
	return &Exporter{cfg: cfg, cols: cols, site: site, creds: creds}, nil
}

// Close releases the PostgreSQL connection pool, if initialized.
func (x *Exporter) Close() {
	x.mu.Lock()
	pool := x.pool
	x.pool = nil
	x.mu.Unlock()
	if pool != nil {
		pool.Close()
	}
}

// Export writes every reading of the event in one transaction. On failure it hands the event to
// the SDK store-and-forward (when enabled) and stops the pipeline.
func (x *Exporter) Export(ctx interfaces.AppFunctionContext, data any) (bool, any) {
	event, err := toEvent(data)
	if err != nil {
		return false, err
	}
	rows := Rows(x.site, x.cols, event)
	if len(rows) == 0 {
		return false, nil
	}
	if err := x.write(rows); err != nil {
		if isPermanentPGError(err) {
			ctx.LoggingClient().Errorf("timescale export of %d reading(s) from %s failed permanently (not retrying): %v", len(rows), event.DeviceName, err)
			return false, err
		}
		if payload, mErr := json.Marshal(event); mErr == nil {
			ctx.SetRetryData(payload)
		}
		ctx.LoggingClient().Errorf("timescale export of %d reading(s) from %s failed: %v", len(rows), event.DeviceName, err)
		return false, err
	}
	ctx.LoggingClient().Debugf("timescale export: wrote %d reading(s) from %s", len(rows), event.DeviceName)
	return true, data
}

func (x *Exporter) write(rows [][]any) error {
	pool, err := x.connect()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), x.timeout())
	defer cancel()
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		batch := &pgx.Batch{}
		for _, args := range rows {
			batch.Queue(x.cfg.InsertSQL, args...)
		}
		return tx.SendBatch(ctx, batch).Close()
	})
	if err != nil && isAuthPGError(err) {
		x.Close()
	}
	return err
}

func (x *Exporter) connect() (*pgxpool.Pool, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.pool != nil {
		return x.pool, nil
	}
	user, password, err := x.creds()
	if err != nil {
		return nil, fmt.Errorf("reading secret %q: %w", x.cfg.SecretName, err)
	}
	pcfg, err := pgxpool.ParseConfig(connURL(x.cfg, user, password, x.timeout()))
	if err != nil {
		return nil, fmt.Errorf("TimescaleExport connection settings: %w", err)
	}
	pcfg.BeforeConnect = func(_ context.Context, cc *pgx.ConnConfig) error {
		u, p, err := x.creds()
		if err != nil {
			return fmt.Errorf("reading secret %q: %w", x.cfg.SecretName, err)
		}
		cc.User = u
		cc.Password = p
		return nil
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), pcfg)
	if err != nil {
		return nil, err
	}
	x.pool = pool
	return pool, nil
}

// connURL builds a postgres:// URL; url.URL escapes the user name and password.
func connURL(cfg Config, user, password string, timeout time.Duration) string {
	sslMode := cfg.SSLMode
	if sslMode == "" {
		sslMode = "require"
	}
	q := url.Values{}
	q.Set("sslmode", sslMode)
	q.Set("connect_timeout", strconv.Itoa(max(1, int(timeout.Seconds()))))
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(user, password),
		Host:     net.JoinHostPort(cfg.Host, cfg.Port),
		Path:     "/" + cfg.Database,
		RawQuery: q.Encode(),
	}
	return u.String()
}

func (x *Exporter) timeout() time.Duration {
	if d, err := time.ParseDuration(x.cfg.ConnectTimeout); err == nil && d > 0 {
		return d
	}
	return 5 * time.Second
}

// toEvent accepts the Event the SDK decodes from the bus, or the JSON stored for a retry.
func toEvent(data any) (dtos.Event, error) {
	switch v := data.(type) {
	case dtos.Event:
		return v, nil
	case *dtos.Event:
		if v == nil {
			return dtos.Event{}, errors.New("timescale export: nil Event pointer")
		}
		return *v, nil
	case []byte:
		var e dtos.Event
		if err := json.Unmarshal(v, &e); err != nil {
			return e, fmt.Errorf("timescale export: stored retry data is not an Event: %w", err)
		}
		return e, nil
	default:
		return dtos.Event{}, fmt.Errorf("timescale export: unexpected data type %T", data)
	}
}

func text(r dtos.BaseReading) any {
	if r.ValueType == common.ValueTypeObject || r.ObjectValue != nil {
		b, err := json.Marshal(r.ObjectValue)
		if err != nil {
			return nil
		}
		return string(b)
	}
	return r.Value
}

func number(r dtos.BaseReading) any {
	switch r.ValueType {
	case common.ValueTypeBool, common.ValueTypeString, common.ValueTypeObject, common.ValueTypeBinary:
		return nil
	}
	if strings.HasSuffix(r.ValueType, "Array") {
		return nil
	}
	f, err := strconv.ParseFloat(r.Value, 64)
	if err != nil {
		return nil
	}
	return f
}

func boolean(r dtos.BaseReading) any {
	if r.ValueType != common.ValueTypeBool {
		return nil
	}
	b, err := strconv.ParseBool(r.Value)
	if err != nil {
		return nil
	}
	return b
}

// tags merges event and reading tags (reading wins) as JSON, or NULL when there are none.
func tags(e dtos.Event, r dtos.BaseReading) any {
	if len(e.Tags) == 0 && len(r.Tags) == 0 {
		return nil
	}
	merged := map[string]any{}
	for k, v := range e.Tags {
		merged[k] = v
	}
	for k, v := range r.Tags {
		merged[k] = v
	}
	b, err := json.Marshal(merged)
	if err != nil {
		return nil
	}
	return string(b)
}

// SplitList splits a comma-separated configuration value, dropping blanks.
func SplitList(s string) []string { return splitList(s) }

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func readingTime(e dtos.Event, r dtos.BaseReading) time.Time {
	if r.Origin > 0 {
		return time.Unix(0, r.Origin).UTC()
	}
	if e.Origin > 0 {
		return time.Unix(0, e.Origin).UTC()
	}
	return time.Now().UTC()
}

// isPermanentPGError reports PostgreSQL errors that will never succeed on retry
// (data/constraint violations or static SQL/column/type mismatches).
func isPermanentPGError(err error) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	if strings.HasPrefix(pgErr.Code, "22") || strings.HasPrefix(pgErr.Code, "23") {
		return true
	}
	switch pgErr.Code {
	case "42601", "42703", "42804", "42883":
		return true
	default:
		return false
	}
}

func isAuthPGError(err error) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	return strings.HasPrefix(pgErr.Code, "28")
}

func fieldNames() string {
	names := make([]string, 0, len(Fields))
	for n := range Fields {
		names = append(names, n)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}
