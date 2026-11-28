package platform

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/internal/api"
	bridge "github.com/AlexxIT/go2rtc/internal/xiaomi"
	"github.com/AlexxIT/go2rtc/pkg/xiaomi/miss"
)

type cameraControlBackend interface {
	Controller(Channel) bridge.PanTiltController
	Presets(context.Context, SourceConfig) ([]bridge.CameraPreset, error)
	Recall(context.Context, SourceConfig, int) error
}
type xiaomiCameraBackend struct{}

func (xiaomiCameraBackend) Controller(c Channel) bridge.PanTiltController {
	return bridge.ConnectedPanTilt(c.Alternatives)
}
func (xiaomiCameraBackend) Presets(ctx context.Context, c SourceConfig) ([]bridge.CameraPreset, error) {
	return bridge.CameraPresets(ctx, c.Model, c.AccountRef, c.Region, c.DID)
}
func (xiaomiCameraBackend) Recall(ctx context.Context, c SourceConfig, id int) error {
	return bridge.CameraRecallPreset(ctx, c.Model, c.AccountRef, c.Region, c.DID, id)
}

type cameraControlState struct {
	gate   chan struct{}
	mu     sync.Mutex
	cancel context.CancelFunc
}

func (s *Server) cameraControlAPI(w http.ResponseWriter, r *http.Request, id, resource string) {
	c, ok := s.channel(id)
	if !ok {
		bad(w, 404, "摄像头不存在")
		return
	}
	capabilities := miss.ControlsForModel(c.Model)
	supported := capabilities.PanTilt && (c.Lens == 1 || capabilities.SharedPanTilt && c.Lens == 2)
	// Both CW501D views operate the same physical motor. Reuse a connected
	// approved sibling lens rather than opening another camera session.
	if capabilities.SharedPanTilt {
		for _, sibling := range s.channels {
			if sibling.ID != c.ID && sibling.DeviceID == c.DeviceID && sibling.Model == c.Model {
				c.Alternatives = append(append([]string(nil), c.Alternatives...), sibling.Alternatives...)
			}
		}
	}
	if resource == "controls" && (r.Method == "GET" || r.Method == "HEAD") {
		ready := supported && s.cameraBackend.Controller(c) != nil
		jsonResponse(w, map[string]any{"supported": supported, "pan_tilt": supported, "presets": supported && capabilities.PresetService != 0, "shared_pan_tilt": capabilities.SharedPanTilt, "ready": ready, "max_duration_ms": 1000})
		return
	}
	if !supported {
		bad(w, 501, "此型号尚未完成摄像头控制验证")
		return
	}
	var source SourceConfig
	for _, candidate := range c.Sources {
		if candidate.Model == c.Model {
			source = candidate
			break
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	stopShutdown := context.AfterFunc(s.ctx, cancel)
	defer stopShutdown()
	if resource == "presets" && r.Method == "GET" {
		if capabilities.PresetService == 0 {
			bad(w, 501, "此型号未提供常看位置接口，可使用方向键控制")
			return
		}
		if source.AccountRef == "" || source.DID == "" {
			bad(w, 409, "摄像头账号信息不可用")
			return
		}
		presets, err := s.cameraBackend.Presets(ctx, source)
		if err != nil {
			bad(w, 502, "常看位置读取失败，请检查小米账号授权和设备在线状态")
			return
		}
		jsonResponse(w, map[string]any{"presets": presets})
		return
	}
	if resource != "controls" || r.Method != "POST" {
		bad(w, 405, "此接口不支持该操作")
		return
	}
	var input struct {
		Operation string `json:"operation"`
		Duration  int    `json:"duration_ms"`
		PresetID  *int   `json:"preset_id"`
	}
	if body(r, &input) != nil {
		bad(w, 400, "控制参数无效")
		return
	}
	operations := map[string]int{"stop": 0, "left": 1, "right": 2, "up": 3, "down": 4}
	operation, valid := operations[input.Operation]
	if !valid && input.Operation != "preset" {
		bad(w, 400, "请选择方向、停止或常看位置")
		return
	}
	if input.Duration == 0 {
		input.Duration = 250
	}
	if input.Operation != "stop" && (input.Duration < 1 || input.Duration > 1000) {
		bad(w, 400, "单次移动需在 1～1000 毫秒之间")
		return
	}
	if input.Operation == "preset" && (input.PresetID == nil || *input.PresetID < 0 || *input.PresetID > 64) {
		bad(w, 400, "常看位置编号无效")
		return
	}
	if input.Operation == "preset" && capabilities.PresetService == 0 {
		bad(w, 501, "此型号未提供常看位置接口，可使用方向键控制")
		return
	}
	s.cameraLifecycleMu.Lock()
	if s.cameraClosed || s.ctx.Err() != nil {
		s.cameraLifecycleMu.Unlock()
		bad(w, 503, "服务正在关闭，请稍后重试")
		return
	}
	s.cameraWG.Add(1)
	s.cameraLifecycleMu.Unlock()
	defer s.cameraWG.Done()
	value, _ := s.cameraControls.LoadOrStore(c.DeviceID, &cameraControlState{gate: make(chan struct{}, 1)})
	state := value.(*cameraControlState)
	controller := s.cameraBackend.Controller(c)
	if input.Operation == "stop" {
		state.mu.Lock()
		if state.cancel != nil {
			state.cancel()
		}
		state.mu.Unlock()
		if controller != nil {
			if err := cameraDirection(ctx, controller, 0); err != nil {
				bad(w, 502, "停止命令未能发送，请检查摄像头连接")
				return
			}
		}
		jsonResponse(w, map[string]bool{"sent": controller != nil})
		return
	}
	if controller == nil {
		bad(w, 503, "请先打开摄像头实时画面，局域网或中继连接就绪后再控制")
		return
	}
	select {
	case state.gate <- struct{}{}:
		defer func() { <-state.gate }()
	default:
		bad(w, 409, "摄像头正在执行操作，请稍后重试或点击停止")
		return
	}
	state.mu.Lock()
	state.cancel = cancel
	state.mu.Unlock()
	defer func() { state.mu.Lock(); state.cancel = nil; state.mu.Unlock() }()
	check := api.SessionCheck(r)
	allowed := func() bool { return check == nil || check() }
	if !allowed() {
		bad(w, 401, "登录已失效，请重新登录")
		return
	}
	var err error
	if input.Operation == "preset" {
		if source.AccountRef == "" || source.DID == "" {
			bad(w, 409, "摄像头账号信息不可用")
			return
		}
		err = s.cameraBackend.Recall(ctx, source, *input.PresetID)
	} else {
		err = runCameraMove(ctx, controller, operation, time.Duration(input.Duration)*time.Millisecond, allowed)
	}
	if err != nil {
		bad(w, 502, "控制未完成，请检查连接或重新登录后重试")
		return
	}
	jsonResponse(w, map[string]any{"sent": true, "operation": input.Operation})
}

func runCameraMove(ctx context.Context, controller bridge.PanTiltController, operation int, duration time.Duration, allowed func() bool) (err error) {
	// A relay round trip can exceed a motor step. Bound acknowledgement waits
	// separately so a delivered step is not reported as failed after 100 ms.
	ctx, cancel := context.WithTimeout(ctx, duration+2*time.Second)
	defer cancel()
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer stopCancel()
		if stopErr := cameraDirection(stopCtx, controller, 0); err == nil {
			err = stopErr
		}
	}()
	deadline := time.NewTimer(duration)
	defer deadline.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !allowed() {
			return errors.New("camera control authorization expired")
		}
		if err = cameraDirection(ctx, controller, operation); err != nil {
			return err
		}
		select {
		case <-deadline.C:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

func cameraDirection(ctx context.Context, c bridge.PanTiltController, operation int) error {
	if sender, ok := c.(interface {
		SetDirectionContext(context.Context, int) error
	}); ok {
		return sender.SetDirectionContext(ctx, operation)
	}
	return c.SetDirection(operation)
}
