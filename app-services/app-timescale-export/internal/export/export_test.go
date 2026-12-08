package export

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/edgexfoundry/go-mod-core-contracts/v4/common"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/dtos"
	"github.com/jackc/pgx/v5/pgconn"
)

func reading(name, valueType, value string) dtos.BaseReading {
	return dtos.BaseReading{
		Id: "r-" + name, Origin: 1_700_000_000_000_000_000, DeviceName: "Dev", ProfileName: "Prof",
		ResourceName: name, ValueType: valueType, Units: "V", SimpleReading: dtos.SimpleReading{Value: value},
	}
}

func TestParseColumns(t *testing.T) {
	ok := Config{InsertSQL: "INSERT INTO t VALUES ($1, $2)", Columns: "time, device"}
	if cols, err := ParseColumns(ok); err != nil || len(cols) != 2 {
		t.Fatalf("valid config rejected: %v %v", cols, err)
	}
	bad := []Config{
		{InsertSQL: "", Columns: "time"},
		{InsertSQL: "INSERT INTO t VALUES ($1)", Columns: ""},
		{InsertSQL: "INSERT INTO t VALUES ($1)", Columns: "nope"},
		{InsertSQL: "INSERT INTO t VALUES ($1, $2)", Columns: "time"},
		{InsertSQL: "INSERT INTO t VALUES ($0, $1)", Columns: "time, device"},
		{InsertSQL: "INSERT INTO t VALUES ($1, $3)", Columns: "time, device, resource"},
	}
	for _, c := range bad {
		if _, err := ParseColumns(c); err == nil {
			t.Errorf("expected error for %+v", c)
		}
	}
}

func TestRows(t *testing.T) {
	e := dtos.Event{Id: "e1", SourceName: "src", Readings: []dtos.BaseReading{
		reading("Volt", common.ValueTypeFloat32, "12.5"),
		reading("On", common.ValueTypeBool, "true"),
		reading("Img", common.ValueTypeBinary, ""),
	}}
	cols := []string{"time", "plant", "device", "source", "resource", "value_number", "value_bool", "value_text"}
	rows := Rows(Site{Plant: "dat"}, cols, e)
	if len(rows) != 2 {
		t.Fatalf("want 2 rows (binary skipped), got %d", len(rows))
	}
	if ts := rows[0][0].(time.Time); ts.UnixNano() != 1_700_000_000_000_000_000 {
		t.Errorf("time = %v", ts)
	}
	if rows[0][1] != "dat" || rows[0][2] != "Dev" || rows[0][3] != "src" || rows[0][4] != "Volt" {
		t.Errorf("identity fields = %v", rows[0][:5])
	}
	if rows[0][5] != 12.5 || rows[0][6] != nil || rows[0][7] != "12.5" {
		t.Errorf("float reading values = %v", rows[0][5:])
	}
	if rows[1][5] != nil || rows[1][6] != true {
		t.Errorf("bool reading values = %v", rows[1][5:])
	}
}

func TestToEventFromRetryData(t *testing.T) {
	e := dtos.Event{Id: "e1", DeviceName: "Dev", Readings: []dtos.BaseReading{reading("Volt", common.ValueTypeUint16, "7")}}
	b, _ := json.Marshal(e)
	got, err := toEvent(b)
	if err != nil || got.Id != "e1" || len(got.Readings) != 1 {
		t.Fatalf("toEvent(json) = %+v, %v", got, err)
	}
	if _, err := toEvent(42); err == nil {
		t.Error("expected error for unexpected type")
	}
}

func TestConnURLEscapesCredentials(t *testing.T) {
	u := connURL(Config{Host: "db", Port: "5432", Database: "telemetry", SSLMode: "disable"}, "edge x", "p@ss/word", 5*time.Second)
	if !strings.Contains(u, "edge%20x:p%40ss%2Fword@db:5432/telemetry") || !strings.Contains(u, "sslmode=disable") {
		t.Errorf("connURL = %s", u)
	}
}

func TestNewValidatesConnectionConfig(t *testing.T) {
	base := Config{
		Host:           "db",
		Port:           "5432",
		Database:       "telemetry",
		SecretName:     "timescale",
		ConnectTimeout: "5s",
		InsertSQL:      "INSERT INTO t VALUES ($1)",
		Columns:        "time",
	}
	if _, err := New(base, Site{}, nil); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	bad := []Config{
		func() Config { c := base; c.Host = ""; return c }(),
		func() Config { c := base; c.Port = "not-a-port"; return c }(),
		func() Config { c := base; c.Port = "70000"; return c }(),
		func() Config { c := base; c.Database = ""; return c }(),
		func() Config { c := base; c.SecretName = ""; return c }(),
		func() Config { c := base; c.ConnectTimeout = "5sec"; return c }(),
		func() Config { c := base; c.ConnectTimeout = "-1s"; return c }(),
	}
	for _, c := range bad {
		if _, err := New(c, Site{}, nil); err == nil {
			t.Errorf("expected error for %+v", c)
		}
	}
}

func TestToEventNilPointerAndZeroOrigin(t *testing.T) {
	var nilPtr *dtos.Event
	if _, err := toEvent(nilPtr); err == nil {
		t.Fatal("expected error for typed nil *dtos.Event")
	}

	r := reading("Volt", common.ValueTypeFloat32, "1.0")
	r.Origin = 0
	e := dtos.Event{Origin: 1_700_000_000_000_000_000, Readings: []dtos.BaseReading{r}}
	rows := Rows(Site{}, []string{"time"}, e)
	if ts := rows[0][0].(time.Time); ts.UnixNano() != e.Origin {
		t.Errorf("expected fallback to event.Origin, got %v", ts)
	}

	e.Origin = 0
	rows = Rows(Site{}, []string{"time"}, e)
	if ts := rows[0][0].(time.Time); ts.Year() < 2020 {
		t.Errorf("expected fallback to current UTC time, got %v", ts)
	}
}

func TestPermanentAndAuthPGErrors(t *testing.T) {
	for _, code := range []string{"22P02", "23505", "42601", "42703", "42804"} {
		if !isPermanentPGError(&pgconn.PgError{Code: code}) {
			t.Errorf("expected SQLSTATE %s to be permanent", code)
		}
	}
	for _, code := range []string{"08006", "28P01", "42P01", "53300"} {
		if isPermanentPGError(&pgconn.PgError{Code: code}) {
			t.Errorf("expected SQLSTATE %s to remain retryable", code)
		}
	}
	if !isAuthPGError(&pgconn.PgError{Code: "28P01"}) {
		t.Error("expected 28P01 to be classified as auth error")
	}
}

func TestTagsObjectArraySplitListAndUpdateFromRaw(t *testing.T) {
	// tags() merges event + reading tags, with reading tags winning on conflict
	e := dtos.Event{Tags: map[string]any{"site": "dat", "source": "event"}}
	r := reading("Obj", common.ValueTypeObject, "")
	r.ObjectValue = map[string]any{"k": 1}
	r.Tags = map[string]any{"source": "reading", "ch": 2}
	rawTags, ok := tags(e, r).(string)
	if !ok {
		t.Fatalf("expected JSON string tags, got %T", tags(e, r))
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(rawTags), &decoded); err != nil {
		t.Fatalf("invalid tags JSON: %v", err)
	}
	if decoded["site"] != "dat" || decoded["source"] != "reading" {
		t.Errorf("merged tags = %v", decoded)
	}
	if tags(dtos.Event{}, dtos.BaseReading{}) != nil {
		t.Error("empty tags should return nil")
	}

	// text() marshals ValueTypeObject; number() returns nil for *Array
	if got := text(r); got != `{"k":1}` {
		t.Errorf("text(object) = %v, want {\"k\":1}", got)
	}
	arr := reading("Arr", common.ValueTypeInt32Array, "[1, 2]")
	if got := number(arr); got != nil {
		t.Errorf("number(Int32Array) = %v, want nil", got)
	}

	// SplitList trims whitespace and drops blanks
	parts := SplitList(" a, , b ,c ")
	if len(parts) != 3 || parts[0] != "a" || parts[1] != "b" || parts[2] != "c" {
		t.Errorf("SplitList = %v", parts)
	}

	// UpdateFromRaw updates only on matching *ServiceConfig
	var dst ServiceConfig
	if dst.UpdateFromRaw("wrong-type") {
		t.Error("UpdateFromRaw should reject wrong type")
	}
	src := &ServiceConfig{TimescaleExport: Config{Host: "tsdb"}}
	if !dst.UpdateFromRaw(src) || dst.TimescaleExport.Host != "tsdb" {
		t.Errorf("UpdateFromRaw failed: %+v", dst)
	}
}
