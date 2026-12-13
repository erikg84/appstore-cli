package envelope

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dallaslabs/appctl/core/apperr"
)

func TestMarshalShape(t *testing.T) {
	env := Envelope{SchemaVersion: SchemaVersion, Verdict: Fail, Command: "upload", Mode: ModeApplied,
		Error: apperr.New(apperr.CodePlayVersionCodeUsed, "Version code 3 has already been used."),
		Meta:  Meta{RunID: "r", StartedAt: "t", Host: "h", AppctlVersion: "v"}}
	raw := env.Marshal()
	if !strings.HasSuffix(string(raw), "\n") || strings.Contains(string(raw), "\\u003c") {
		t.Fatalf("bad encoding: %q", raw)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"schema_version", "verdict", "command", "mode", "result", "warnings", "error", "meta"} {
		if _, ok := m[k]; !ok {
			t.Errorf("missing %s", k)
		}
	}
	if string(m["result"]) != "null" || string(m["warnings"]) != "[]" {
		t.Errorf("result/warnings must be explicit: %s %s", m["result"], m["warnings"])
	}
	var ok Envelope
	ok.Verdict = Pass
	if _, has := mustMap(t, ok.Marshal())["error"]; has {
		t.Error("error must be absent on success")
	}
}

func mustMap(t *testing.T, raw []byte) map[string]any {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestUnencodableResultDegradesToFailure(t *testing.T) {
	env := Envelope{Verdict: Pass, Result: make(chan int)}
	m := mustMap(t, env.Marshal())
	if m["verdict"] != "fail" || m["error"] == nil {
		t.Fatalf("%v", m)
	}
}

func TestRunIDsAreSortableAndUnique(t *testing.T) {
	a, b := NewRunID(time.Unix(1000, 0)), NewRunID(time.Unix(2000, 0))
	if a >= b || a == NewRunID(time.Unix(1000, 0)) {
		t.Fatalf("%s %s", a, b)
	}
}
