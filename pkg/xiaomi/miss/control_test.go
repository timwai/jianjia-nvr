package miss

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/xiaomi/crypto"
)

type controlConnection struct {
	protocol   string
	key        []byte
	mu         sync.Mutex
	operations []int
	active     atomic.Int32
	concurrent atomic.Bool
}

func (c *controlConnection) Protocol() string { return c.protocol }
func (c *controlConnection) Version() string  { return "test" }
func (c *controlConnection) ReadCommand() (uint32, []byte, error) {
	return 0, nil, errors.New("test closed")
}
func (c *controlConnection) ReadPacket() ([]byte, []byte, error) {
	return nil, nil, errors.New("test closed")
}
func (c *controlConnection) WritePacket([]byte, []byte) error { return nil }
func (c *controlConnection) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (c *controlConnection) SetDeadline(time.Time) error      { return nil }
func (c *controlConnection) Close() error                     { return nil }
func (c *controlConnection) WriteCommand(command uint32, payload []byte) error {
	if c.active.Add(1) != 1 {
		c.concurrent.Store(true)
	}
	defer c.active.Add(-1)
	if command != cmdEncoded {
		return errors.New("unencrypted motor command")
	}
	data, e := crypto.Decode(payload, c.key)
	if e != nil {
		return e
	}
	if len(data) < 4 || binary.BigEndian.Uint32(data) != cmdMotorReq {
		return errors.New("wrong motor request")
	}
	var body struct {
		Operation int `json:"operation"`
	}
	if e = json.Unmarshal(data[4:], &body); e != nil {
		return e
	}
	c.mu.Lock()
	c.operations = append(c.operations, body.Operation)
	c.mu.Unlock()
	return nil
}
func TestC700MotorCommandsAreEncryptedAndSerialized(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	conn := &controlConnection{protocol: "cs2+udp", key: key}
	client := &Client{Conn: conn, key: key, model: ModelC700}
	var wg sync.WaitGroup
	for i := 0; i < 25; i++ {
		wg.Add(1)
		go func(op int) {
			defer wg.Done()
			if e := client.SetDirection(op); e != nil {
				t.Error(e)
			}
		}(i % 5)
	}
	wg.Wait()
	if conn.concurrent.Load() || len(conn.operations) != 25 {
		t.Fatal("commands were not serialized", len(conn.operations))
	}
	for _, op := range []int{-1, 5} {
		if client.SetDirection(op) == nil {
			t.Fatal("invalid operation accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !errors.Is(client.SetDirectionContext(ctx, 1), context.Canceled) {
		t.Fatal("canceled movement accepted")
	}
	if len(conn.operations) != 25 {
		t.Fatal("invalid or canceled command sent")
	}
	client.model = "unknown.camera"
	if client.SetDirection(1) == nil {
		t.Fatal("unverified model enabled")
	}
	for _, model := range []string{ModelC700, ModelCloudTai, ModelCW501D, ModelIPC019} {
		client.model = model
		for _, protocol := range []string{"cs2+udp", "cs2+tcp", "cs2+relay"} {
			conn.protocol = protocol
			for op := 0; op <= 4; op++ {
				if err := client.SetDirection(op); err != nil {
					t.Fatal(model, protocol, op, err)
				}
				if conn.operations[len(conn.operations)-1] != op {
					t.Fatal("wrong operation", model, protocol)
				}
			}
		}
		conn.protocol = "tutk"
		if client.SetDirection(1) == nil {
			t.Fatal("unsupported transport enabled", model)
		}
	}
}
