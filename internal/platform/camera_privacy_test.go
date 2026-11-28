package platform

import (
	"context"
	"encoding/json"
	"testing"
)

type fakePrivacyBackend struct {
	fakeCameraBackend
	shielded bool
	writes   int
}

func (b *fakePrivacyBackend) Privacy(_ context.Context, _ SourceConfig, value *bool) (bool, error) {
	if value != nil {
		b.shielded = *value
		b.writes++
	}
	return b.shielded, nil
}
func TestPhysicalPrivacyExplicitSupportedDeviceAndPermissions(t *testing.T) {
	s, _, admin := setupCameraControl(t)
	b := &fakePrivacyBackend{shielded: true}
	s.cameraBackend = b
	w, _ := identityRequest(t, s, admin, "GET", "channels/cam-1/privacy", nil)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var result struct {
		Shielded  bool
		Confirmed bool
	}
	_ = json.Unmarshal(w.Body.Bytes(), &result)
	if !result.Shielded || b.writes != 0 {
		t.Fatal("reading privacy changed camera state")
	}
	w, _ = identityRequest(t, s, admin, "PUT", "channels/cam-1/privacy", map[string]any{"shielded": false})
	if w.Code != 200 || b.shielded || b.writes != 1 {
		t.Fatal(w.Code, w.Body.String())
	}
	w, _ = identityRequest(t, s, admin, "PUT", "channels/cam-1/privacy", map[string]any{})
	if w.Code != 400 || b.writes != 1 {
		t.Fatal("missing state silently toggled camera", w.Code)
	}
	s.channels[0].Model = "unknown.camera"
	w, _ = identityRequest(t, s, admin, "PUT", "channels/cam-1/privacy", map[string]any{"shielded": true})
	if w.Code != 501 || b.writes != 1 {
		t.Fatal("unverified device was controlled", w.Code)
	}
}
