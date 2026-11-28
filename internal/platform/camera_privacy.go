package platform

import (
	"context"
	"net/http"
	"time"

	"github.com/AlexxIT/go2rtc/internal/api"
	bridge "github.com/AlexxIT/go2rtc/internal/xiaomi"
)

type cameraPrivacyBackend interface {
	Privacy(context.Context, SourceConfig, *bool) (bool, error)
}

func (xiaomiCameraBackend) Privacy(ctx context.Context, src SourceConfig, value *bool) (bool, error) {
	return bridge.CameraPhysicalPrivacy(ctx, src.Model, src.AccountRef, src.Region, src.DID, value)
}

func (s *Server) cameraPrivacyAPI(w http.ResponseWriter, r *http.Request, id string) {
	c, ok := s.channel(id)
	if !ok {
		bad(w, 404, "设备不存在")
		return
	}
	if c.Model != "chuangmi.camera.81ac1" {
		if r.Method != "GET" {
			bad(w, 501, "此型号尚未确认物理遮蔽接口")
			return
		}
		jsonResponse(w, map[string]any{"supported": false})
		return
	}
	var input struct {
		Shielded *bool `json:"shielded"`
	}
	if r.Method != "GET" && r.Method != "PUT" {
		bad(w, 405, "此接口不支持该操作")
		return
	}
	if r.Method == "PUT" && (body(r, &input) != nil || input.Shielded == nil) {
		bad(w, 400, "请选择是否物理遮蔽")
		return
	}
	var src SourceConfig
	for _, candidate := range c.Sources {
		if candidate.AccountRef != "" && candidate.DID != "" {
			src = candidate
			break
		}
	}
	backend, ok := s.cameraBackend.(cameraPrivacyBackend)
	if !ok || src.AccountRef == "" {
		bad(w, 409, "设备授权不可用")
		return
	}
	if check := api.SessionCheck(r); check != nil && !check() {
		bad(w, 401, "登录已失效")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	if r.Method == "PUT" {
		value, _ := s.cameraControls.LoadOrStore(c.DeviceID, &cameraControlState{gate: make(chan struct{}, 1)})
		gate := value.(*cameraControlState).gate
		select {
		case gate <- struct{}{}:
			defer func() { <-gate }()
		default:
			bad(w, 409, "设备正在调整，请先停止云台后重试")
			return
		}
	}
	state, err := backend.Privacy(ctx, src, input.Shielded)
	if err != nil {
		bad(w, 502, "遮蔽状态读取或控制失败，请检查设备在线状态与小米授权")
		return
	}
	jsonResponse(w, map[string]any{"supported": true, "shielded": state, "confirmed": input.Shielded == nil || *input.Shielded == state})
}
