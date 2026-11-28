package miss

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
)

const (
	ModelC700     = "chuangmi.camera.81ac1"
	ModelCloudTai = "chuangmi.camera.069a01"
	ModelCW501D   = "isa.camera.cw501d"
	ModelIPC019   = "chuangmi.camera.ipc019"
)

// CameraControls describes device-level commands, independent of the video lens.
// PresetService is zero when the model has no MIoT favourite-area service.
type CameraControls struct {
	PanTilt       bool
	PresetService int
	SharedPanTilt bool
}

func ControlsForModel(model string) CameraControls {
	switch model {
	case ModelC700:
		return CameraControls{PanTilt: true, PresetService: 10}
	case ModelCloudTai, ModelIPC019:
		return CameraControls{PanTilt: true}
	case ModelCW501D:
		return CameraControls{PanTilt: true, PresetService: 9, SharedPanTilt: true}
	default:
		return CameraControls{}
	}
}

func (c *Client) SupportsPanTilt() bool {
	if !ControlsForModel(c.model).PanTilt {
		return false
	}
	switch c.Conn.Protocol() {
	case "cs2+udp", "cs2+tcp", "cs2+relay":
		return true
	default:
		return false
	}
}

func (c *Client) SetDirection(operation int) error {
	return c.SetDirectionContext(context.Background(), operation)
}

func (c *Client) SetDirectionContext(ctx context.Context, operation int) error {
	if !c.SupportsPanTilt() {
		return errors.New("miss: pan/tilt is not supported on this model or transport")
	}
	if operation < 0 || operation > 4 {
		return errors.New("miss: invalid motor direction")
	}
	// MISS motor request: 0 stop, 1 left, 2 right, 3 up, 4 down.
	data := binary.BigEndian.AppendUint32(nil, cmdMotorReq)
	return c.WriteCommandContext(ctx, fmt.Appendf(data, `{"operation":%d}`, operation))
}

func (p *Producer) SupportsPanTilt() bool            { return p.client.SupportsPanTilt() }
func (p *Producer) SetDirection(operation int) error { return p.client.SetDirection(operation) }
func (p *Producer) SetDirectionContext(ctx context.Context, operation int) error {
	return p.client.SetDirectionContext(ctx, operation)
}
