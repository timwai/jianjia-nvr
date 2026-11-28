package xiaomi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/xiaomi/miss"
)

type PanTiltController interface {
	SupportsPanTilt() bool
	SetDirection(int) error
}

// ConnectedPanTilt reuses only approved channel sources. It never dials a camera.
func ConnectedPanTilt(names []string) PanTiltController {
	for _, name := range names {
		if stream := streams.Get(name); stream != nil {
			for _, connection := range stream.ActiveProducers() {
				if controller, ok := connection.(PanTiltController); ok && controller.SupportsPanTilt() {
					return controller
				}
			}
		}
	}
	return nil
}

type CameraPreset struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

func cameraProperty(ctx context.Context, account, region, did, path string, service, property int, value any) (json.RawMessage, error) {
	c, err := getCloud(account)
	if err != nil {
		return nil, errors.New("小米授权不可用，请重新验证账号")
	}
	param := map[string]any{"did": did, "siid": service, "piid": property}
	if value != nil {
		param["value"] = value
	}
	body, _ := json.Marshal(map[string]any{"params": []any{param}})
	data, err := c.WithContext(ctx).Request(GetBaseURL(region), path, string(body), nil)
	if err != nil {
		return nil, errors.New("小米设备控制接口暂时不可用")
	}
	return decodeCameraProperty(data, did, service, property)
}

// C700's camera-control.on property is the device switch used by its physical
// lens blocking mode. Never infer physical shielding support from a generic
// camera power switch on other models.
func CameraPhysicalPrivacy(ctx context.Context, model, account, region, did string, shielded *bool) (bool, error) {
	if model != "chuangmi.camera.81ac1" {
		return false, errors.New("此型号尚未确认物理遮蔽接口")
	}
	if shielded != nil {
		if _, err := cameraProperty(ctx, account, region, did, "/miotspec/prop/set", 2, 1, !*shielded); err != nil {
			return false, err
		}
	}
	raw, err := cameraProperty(ctx, account, region, did, "/miotspec/prop/get", 2, 1, nil)
	if err != nil {
		return false, err
	}
	var on *bool
	if json.Unmarshal(raw, &on) != nil || on == nil {
		return false, errors.New("设备没有返回有效的遮蔽状态")
	}
	return !*on, nil
}

func decodeCameraProperty(data []byte, did string, service, property int) (json.RawMessage, error) {
	type result struct {
		DID   string          `json:"did"`
		SIID  int             `json:"siid"`
		PIID  int             `json:"piid"`
		Code  *int            `json:"code"`
		Value json.RawMessage `json:"value"`
	}
	var results []result
	if strings.HasPrefix(strings.TrimSpace(string(data)), "[") {
		if json.Unmarshal(data, &results) != nil {
			return nil, errors.New("设备控制响应格式无效")
		}
	} else {
		var envelope struct {
			Code   int      `json:"code"`
			Result []result `json:"result"`
		}
		if json.Unmarshal(data, &envelope) != nil || envelope.Code != 0 {
			return nil, errors.New("小米拒绝设备控制请求")
		}
		results = envelope.Result
	}
	for _, row := range results {
		if row.DID == did && row.SIID == service && row.PIID == property && row.Code != nil && *row.Code == 0 {
			return row.Value, nil
		}
	}
	return nil, errors.New("设备未接受控制请求，请检查在线状态和账号权限")
}

func CameraPresets(ctx context.Context, model, account, region, did string) ([]CameraPreset, error) {
	service := miss.ControlsForModel(model).PresetService
	if service == 0 {
		return nil, errors.New("此型号未提供常看位置接口")
	}
	value, err := cameraProperty(ctx, account, region, did, "/miotspec/prop/get", service, 1, nil)
	if err != nil {
		return nil, err
	}
	return parseCameraPresets(value)
}

func CameraRecallPreset(ctx context.Context, model, account, region, did string, id int) error {
	presets, err := CameraPresets(ctx, model, account, region, did)
	if err != nil {
		return err
	}
	for _, p := range presets {
		if p.ID == id {
			_, err = cameraProperty(ctx, account, region, did, "/miotspec/prop/set", miss.ControlsForModel(model).PresetService, 2, &id)
			return err
		}
	}
	return errors.New("常看位置不存在，请刷新列表")
}

func parseCameraPresets(value json.RawMessage) ([]CameraPreset, error) {
	var encoded *string
	if json.Unmarshal(value, &encoded) != nil || encoded == nil {
		return nil, errors.New("常看位置响应格式无效")
	}
	if *encoded == "" {
		return []CameraPreset{}, nil
	}
	var rows []struct {
		Index    *int   `json:"idx"`
		Location *int   `json:"location"`
		Name     string `json:"name"`
	}
	if json.Unmarshal([]byte(*encoded), &rows) != nil || len(rows) > 65 {
		return nil, errors.New("常看位置列表无效")
	}
	out := make([]CameraPreset, 0, len(rows))
	seen := map[int]bool{}
	for _, r := range rows {
		id := r.Location
		if id == nil {
			id = r.Index
		}
		if id == nil || *id < 0 || *id > 64 || seen[*id] {
			return nil, errors.New("常看位置编号无效")
		}
		seen[*id] = true
		name := r.Name
		if raw, e := base64.StdEncoding.DecodeString(name); e == nil && len(raw) > 0 && utf8.Valid(raw) && strings.IndexFunc(string(raw), func(r rune) bool { return !unicode.IsPrint(r) }) < 0 {
			name = string(raw)
		}
		if strings.TrimSpace(name) == "" {
			name = "常看位置 " + strconv.Itoa(*id+1)
		}
		if len([]rune(name)) > 100 {
			name = string([]rune(name)[:100])
		}
		out = append(out, CameraPreset{ID: *id, Name: name})
	}
	return out, nil
}
