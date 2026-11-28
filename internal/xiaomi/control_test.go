package xiaomi

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestC700PresetDiscoveryParsesLocationsAndNames(t *testing.T) {
	value, _ := json.Marshal(`[{"idx":0,"name":"5a6i5Y6F"},{"location":3,"name":"Home"}]`)
	presets, e := parseCameraPresets(value)
	if e != nil || len(presets) != 2 || presets[0].ID != 0 || presets[0].Name != "客厅" || presets[1].Name != "Home" {
		t.Fatal(presets, e)
	}
	for _, raw := range []string{`null`, `123`, `"private-bad-json"`, `"[{\"idx\":1},{\"location\":1}]"`, `"[{\"idx\":99}]"`, `"[{\"name\":\"missing\"}]"`} {
		if _, e = parseCameraPresets([]byte(raw)); e == nil {
			t.Fatal("invalid preset list accepted", raw)
		} else if strings.Contains(e.Error(), "private-bad-json") {
			t.Fatal("private response echoed")
		}
	}
	for _, raw := range []string{`""`, `"[]"`} {
		p, e := parseCameraPresets([]byte(raw))
		if e != nil || len(p) != 0 {
			t.Fatal(p, e)
		}
	}
}
func TestCameraPropertyRequiresMatchingSuccessfulResult(t *testing.T) {
	good := []byte(`{"code":0,"result":[{"did":"test-device","siid":10,"piid":1,"code":0,"value":"[]"}]}`)
	if _, e := decodeCameraProperty(good, "test-device", 10, 1); e != nil {
		t.Fatal(e)
	}
	for _, raw := range []string{`{}`, `{"code":5,"result":[]}`, `[{"did":"test-device","siid":10,"piid":1}]`, `[{"did":"other-device","siid":10,"piid":1,"code":0}]`, `[{"did":"test-device","siid":10,"piid":2,"code":0}]`, `[{"did":"test-device","siid":10,"piid":1,"code":-1}]`} {
		if _, e := decodeCameraProperty([]byte(raw), "test-device", 10, 1); e == nil {
			t.Fatal("unsuccessful property accepted", raw)
		}
	}
	if _, e := decodeCameraProperty(good, "test-device", 9, 1); e == nil {
		t.Fatal("C700 response accepted for dual camera")
	}
	dual := []byte(`[{"did":"test-device","siid":9,"piid":1,"code":0,"value":"[]"}]`)
	if _, e := decodeCameraProperty(dual, "test-device", 9, 1); e != nil {
		t.Fatal(e)
	}
}
