package miss

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
)

const ModelC700 = "chuangmi.camera.81ac1"

// Only the C700 LAN motor mapping has been selected for initial validation.
func (c *Client) SupportsPanTilt() bool {
	return c.model == ModelC700 && (c.Conn.Protocol() == "cs2+udp" || c.Conn.Protocol() == "cs2+tcp")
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
