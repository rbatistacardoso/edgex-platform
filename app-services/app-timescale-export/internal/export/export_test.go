package export

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/edgexfoundry/go-mod-core-contracts/v4/common"
	"github.com/edgexfoundry/go-mod-core-contracts/v4/dtos"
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
