package platform

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/internal/api"
	bridge "github.com/AlexxIT/go2rtc/internal/xiaomi"
	"github.com/AlexxIT/go2rtc/pkg/xiaomi/miss"
)

type fakeCameraMotor struct {
	mu         sync.Mutex
	operations []int
	block      chan struct{}
	entered    chan struct{}
	once       sync.Once
	fail       bool
}

func (m *fakeCameraMotor) SupportsPanTilt() bool { return true }
func (m *fakeCameraMotor) SetDirection(op int) error {
	return m.SetDirectionContext(context.Background(), op)
}
func (m *fakeCameraMotor) SetDirectionContext(ctx context.Context, op int) error {
	m.mu.Lock()
	m.operations = append(m.operations, op)
	m.mu.Unlock()
	if op > 0 {
		if m.entered != nil {
			m.once.Do(func() { close(m.entered) })
		}
		if m.fail {
			return errors.New("test private connection url must not leak")
		}
		if m.block != nil {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-m.block:
			}
		}
	}
	return nil
}
func (m *fakeCameraMotor) last() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.operations) == 0 {
		return -1
	}
	return m.operations[len(m.operations)-1]
}

type fakeCameraBackend struct {
	motor          *fakeCameraMotor
	mu             sync.Mutex
	reads, recalls int
	fail           bool
}

func (b *fakeCameraBackend) Controller(Channel) bridge.PanTiltController {
	if b.motor == nil {
		return nil
	}
	return b.motor
}
func (b *fakeCameraBackend) Presets(context.Context, SourceConfig) ([]bridge.CameraPreset, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.reads++
	if b.fail {
		return nil, errors.New("private cloud data")
	}
	return []bridge.CameraPreset{{ID: 0, Name: "客厅"}}, nil
}
func (b *fakeCameraBackend) Recall(_ context.Context, _ SourceConfig, id int) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.recalls++
	if id != 0 {
		return errors.New("missing preset")
	}
	return nil
}
func setupCameraControl(t *testing.T) (*Server, *fakeCameraBackend, *http.Cookie) {
	s := identityServer(t)
	admin, _ := setupIdentity(t, s)
	s.channels[0].Model = miss.ModelC700
	s.channels[0].Lens = 1
	s.channels[0].Sources = []SourceConfig{{Model: miss.ModelC700, AccountRef: "test-account", DID: "test-device", Region: "cn"}}
	b := &fakeCameraBackend{motor: &fakeCameraMotor{}}
	s.cameraBackend = b
	return s, b, admin
}
func TestCameraControlsAdminAndModelBoundaries(t *testing.T) {
	s, b, admin := setupCameraControl(t)
	for _, role := range []string{"member", "viewer"} {
		u := addIdentity(t, s, admin, "control-"+role, role, []string{"cam-1"})
		cookie := loginIdentity(t, s, u.Username)
		for _, route := range []string{"controls", "presets"} {
			w, _ := identityRequest(t, s, cookie, "GET", "channels/cam-1/"+route, nil)
			if w.Code != 403 {
				t.Fatal(role, route, w.Code)
			}
		}
		w, _ := identityRequest(t, s, cookie, "POST", "channels/cam-1/controls", map[string]any{"operation": "left"})
		if w.Code != 403 {
			t.Fatal("member could move camera", w.Code)
		}
	}
	w, _ := identityRequest(t, s, nil, "POST", "channels/cam-1/controls", map[string]any{"operation": "left"})
	if w.Code != 401 {
		t.Fatal("anonymous control allowed", w.Code)
	}
	s.channels[0].Model = "unknown.camera"
	w, _ = identityRequest(t, s, admin, "POST", "channels/cam-1/controls", map[string]any{"operation": "left"})
	if w.Code != 501 {
		t.Fatal("unverified model controlled", w.Code)
	}
	if b.motor.last() != -1 || b.reads != 0 {
		t.Fatal("unauthorized operation reached device")
	}
}
func TestCameraControlsValidationAndStopIdle(t *testing.T) {
	s, b, admin := setupCameraControl(t)
	for _, v := range []map[string]any{{"operation": "format"}, {"operation": "left", "duration_ms": 1001}, {"operation": "left", "duration_ms": -1}, {"operation": "preset"}, {"operation": "preset", "preset_id": 65}} {
		w, _ := identityRequest(t, s, admin, "POST", "channels/cam-1/controls", v)
		if w.Code != 400 {
			t.Fatal("invalid command accepted", v, w.Code)
		}
	}
	b.motor = nil
	w, _ := identityRequest(t, s, admin, "GET", "channels/cam-1/controls", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"ready":false`) {
		t.Fatal(w.Body.String())
	}
	w, _ = identityRequest(t, s, admin, "POST", "channels/cam-1/controls", map[string]any{"operation": "stop"})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"sent":false`) {
		t.Fatal("idle stop tried to dial", w.Code, w.Body.String())
	}
	w, _ = identityRequest(t, s, admin, "POST", "channels/cam-1/controls", map[string]any{"operation": "left"})
	if w.Code != 503 {
		t.Fatal("unconnected control accepted", w.Code)
	}
}
func TestCameraMoveAlwaysStops(t *testing.T) {
	for _, reason := range []string{"finished", "failure", "canceled", "revoked"} {
		t.Run(reason, func(t *testing.T) {
			m := &fakeCameraMotor{fail: reason == "failure"}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if reason == "canceled" {
				cancel()
			}
			err := runCameraMove(ctx, m, 1, 10*time.Millisecond, func() bool { return reason != "revoked" })
			if (reason == "finished") != (err == nil) {
				t.Fatal(reason, err)
			}
			if m.last() != 0 {
				t.Fatal("movement did not finish with stop")
			}
		})
	}
}

func TestCameraMoveStopsWhenSessionIsRevoked(t *testing.T) {
	m := &fakeCameraMotor{entered: make(chan struct{})}
	var allowed atomic.Bool
	allowed.Store(true)
	done := make(chan error, 1)
	go func() { done <- runCameraMove(context.Background(), m, 1, time.Second, allowed.Load) }()
	<-m.entered
	allowed.Store(false)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("revoked movement succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("revoked movement kept running")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.operations) != 2 || m.operations[0] != 1 || m.operations[1] != 0 {
		t.Fatal("movement continued after revocation", m.operations)
	}
}
func TestCameraStopPreemptsActiveMoveAndRejectsOverlap(t *testing.T) {
	s, b, admin := setupCameraControl(t)
	b.motor.block = make(chan struct{})
	b.motor.entered = make(chan struct{})
	done := make(chan int, 1)
	go func() {
		w, _ := identityRequest(t, s, admin, "POST", "channels/cam-1/controls", map[string]any{"operation": "left", "duration_ms": 1000})
		done <- w.Code
	}()
	select {
	case <-b.motor.entered:
	case <-time.After(time.Second):
		t.Fatal("move did not begin")
	}
	w, _ := identityRequest(t, s, admin, "POST", "channels/cam-1/controls", map[string]any{"operation": "right"})
	if w.Code != 409 {
		t.Fatal("overlapping move was queued", w.Code)
	}
	w, _ = identityRequest(t, s, admin, "POST", "channels/cam-1/controls", map[string]any{"operation": "stop"})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("stop did not cancel movement")
	}
	if b.motor.last() != 0 {
		t.Fatal("stop did not remain the final command")
	}
}

func TestCameraShutdownWaitsForStop(t *testing.T) {
	s, b, admin := setupCameraControl(t)
	b.motor.block = make(chan struct{})
	b.motor.entered = make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		identityRequest(t, s, admin, "POST", "channels/cam-1/controls", map[string]any{"operation": "left", "duration_ms": 1000})
	}()
	select {
	case <-b.motor.entered:
	case <-time.After(time.Second):
		t.Fatal("movement did not start")
	}
	if e := s.Close(); e != nil {
		t.Fatal(e)
	}
	if b.motor.last() != 0 {
		t.Fatal("shutdown returned before sending stop")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("movement handler did not finish")
	}
}
func TestCameraPresetsAndErrorsAreSanitized(t *testing.T) {
	s, b, admin := setupCameraControl(t)
	w, _ := identityRequest(t, s, admin, "GET", "channels/cam-1/presets", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "客厅") {
		t.Fatal(w.Code, w.Body.String())
	}
	w, _ = identityRequest(t, s, admin, "POST", "channels/cam-1/controls", map[string]any{"operation": "preset", "preset_id": 0})
	if w.Code != 200 || b.recalls != 1 {
		t.Fatal(w.Code, w.Body.String())
	}
	b.motor.fail = true
	w, _ = identityRequest(t, s, admin, "POST", "channels/cam-1/controls", map[string]any{"operation": "left"})
	if w.Code != 502 || strings.Contains(w.Body.String(), "private") {
		t.Fatal("private error exposed", w.Body.String())
	}
	b.fail = true
	w, _ = identityRequest(t, s, admin, "GET", "channels/cam-1/presets", nil)
	if w.Code != 502 || strings.Contains(w.Body.String(), "private") {
		t.Fatal("cloud error exposed", w.Body.String())
	}
	r := httptest.NewRequest("POST", "http://localhost/api/platform/channels/cam-1/controls", strings.NewReader(`{"operation":"left"}`))
	r.Header.Set("Origin", "http://evil.invalid")
	r.AddCookie(admin)
	w = httptest.NewRecorder()
	s.serve(w, r)
	if w.Code != 403 {
		t.Fatal("cross-site movement accepted", w.Code)
	}
	r = httptest.NewRequest("POST", "http://localhost/api/platform/channels/cam-1/controls", strings.NewReader(`{"operation":"left"}`))
	api.SetSessionCheck(r, func() bool { return false })
	w = httptest.NewRecorder()
	s.cameraControlAPI(w, r, "cam-1", "controls")
	if w.Code != 401 {
		t.Fatal("revoked session moved camera", w.Code)
	}
}

func TestCameraControlsAllConfiguredModels(t *testing.T) {
	for _, model := range []string{miss.ModelC700, miss.ModelCloudTai, miss.ModelCW501D, miss.ModelIPC019} {
		t.Run(model, func(t *testing.T) {
			s, b, admin := setupCameraControl(t)
			s.channels[0].Model = model
			s.channels[0].Sources[0].Model = model
			caps := miss.ControlsForModel(model)
			for _, lens := range []int{1, 2} {
				s.channels[0].Lens = lens
				w, _ := identityRequest(t, s, admin, "GET", "channels/cam-1/controls", nil)
				var response struct {
					Supported, Ready, Presets bool
					Shared                    bool `json:"shared_pan_tilt"`
				}
				if json.Unmarshal(w.Body.Bytes(), &response) != nil {
					t.Fatal(w.Body.String())
				}
				supported := lens == 1 || caps.SharedPanTilt
				if w.Code != 200 || response.Supported != supported || response.Ready != supported || response.Presets != (supported && caps.PresetService != 0) || response.Shared != caps.SharedPanTilt {
					t.Fatal(model, lens, w.Body.String())
				}
				w, _ = identityRequest(t, s, admin, "POST", "channels/cam-1/controls", map[string]any{"operation": "left", "duration_ms": 1})
				expected := 200
				if !supported {
					expected = 501
				}
				if w.Code != expected {
					t.Fatal(model, lens, w.Code, w.Body.String())
				}
			}
			s.channels[0].Lens = 1
			before := b.reads
			w, _ := identityRequest(t, s, admin, "GET", "channels/cam-1/presets", nil)
			if caps.PresetService == 0 {
				if w.Code != 501 || b.reads != before {
					t.Fatal("unsupported preset reached cloud", w.Code)
				}
				w, _ = identityRequest(t, s, admin, "POST", "channels/cam-1/controls", map[string]any{"operation": "preset", "preset_id": 0})
				if w.Code != 501 || b.recalls != 0 {
					t.Fatal("unsupported recall reached cloud", w.Code)
				}
			} else if w.Code != 200 {
				t.Fatal(w.Body.String())
			}
		})
	}
}

func TestDualLensControlsShareDeviceGate(t *testing.T) {
	s, b, admin := setupCameraControl(t)
	s.channels[0].Model = miss.ModelCW501D
	sibling := s.channels[0]
	sibling.ID = "cam-2"
	sibling.Lens = 2
	s.channels = append(s.channels, sibling)
	b.motor.block = make(chan struct{})
	b.motor.entered = make(chan struct{})
	done := make(chan int, 1)
	go func() {
		w, _ := identityRequest(t, s, admin, "POST", "channels/cam-1/controls", map[string]any{"operation": "left"})
		done <- w.Code
	}()
	select {
	case <-b.motor.entered:
	case <-time.After(time.Second):
		t.Fatal("movement did not start")
	}
	w, _ := identityRequest(t, s, admin, "POST", "channels/cam-2/controls", map[string]any{"operation": "right"})
	if w.Code != 409 {
		t.Fatal("sibling lens queued a second movement", w.Code)
	}
	w, _ = identityRequest(t, s, admin, "POST", "channels/cam-2/controls", map[string]any{"operation": "stop"})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("sibling stop failed to cancel")
	}
	if b.motor.last() != 0 {
		t.Fatal("dual lens motor did not stop")
	}
}

type sourceBoundCameraBackend struct {
	fakeCameraBackend
	active   string
	observed []string
}

func (b *sourceBoundCameraBackend) Controller(c Channel) bridge.PanTiltController {
	b.observed = append([]string(nil), c.Alternatives...)
	for _, name := range c.Alternatives {
		if name == b.active {
			return b.motor
		}
	}
	return nil
}
func TestDualLensReusesOnlyApprovedSiblingSources(t *testing.T) {
	s, _, admin := setupCameraControl(t)
	s.channels[0].Model = miss.ModelCW501D
	s.channels[0].DeviceID = "device-a"
	s.channels[0].Alternatives = []string{"lens-1"}
	sibling := s.channels[0]
	sibling.ID = "cam-2"
	sibling.Lens = 2
	sibling.Alternatives = []string{"lens-2"}
	unrelated := sibling
	unrelated.ID = "cam-3"
	unrelated.DeviceID = "device-b"
	unrelated.Alternatives = []string{"other-device"}
	s.channels = append(s.channels, sibling, unrelated)
	b := &sourceBoundCameraBackend{fakeCameraBackend: fakeCameraBackend{motor: &fakeCameraMotor{}}, active: "lens-2"}
	s.cameraBackend = b
	w, _ := identityRequest(t, s, admin, "GET", "channels/cam-1/controls", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"ready":true`) {
		t.Fatal("connected sibling was not reused", w.Body.String())
	}
	if len(b.observed) != 2 || b.observed[0] != "lens-1" || b.observed[1] != "lens-2" {
		t.Fatal("unapproved source used", b.observed)
	}
	b.active = "other-device"
	w, _ = identityRequest(t, s, admin, "POST", "channels/cam-1/controls", map[string]any{"operation": "left"})
	if w.Code != 503 || b.motor.last() != -1 {
		t.Fatal("control crossed device boundary", w.Code)
	}
	if len(s.channels[0].Alternatives) != 1 {
		t.Fatal("control lookup mutated channel sources")
	}
}
