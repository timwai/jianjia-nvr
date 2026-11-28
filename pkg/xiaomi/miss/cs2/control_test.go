package cs2

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"testing"
	"time"
)

func commandACK(channel byte, sequence uint16) []byte {
	b := []byte{magic, msgDrwAck, 0, 6, magicDrw, channel, 0, 1, 0, 0}
	binary.BigEndian.PutUint16(b[8:], sequence)
	return b
}
func TestControlAcknowledgementMatchesChannelAndSequence(t *testing.T) {
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()
	c := &Conn{Conn: client}
	done := make(chan error, 1)
	go func() { done <- c.WriteCommand(0x1001, []byte("motor")) }()
	buffer := make([]byte, 512)
	if _, e := peer.Read(buffer); e != nil {
		t.Fatal(e)
	}
	c.acknowledgeCommand(commandACK(2, 0))
	c.acknowledgeCommand(commandACK(0, 99))
	c.acknowledgeCommand([]byte{magic, msgDrwAck})
	select {
	case e := <-done:
		t.Fatal("unrelated ACK accepted", e)
	case <-time.After(10 * time.Millisecond):
	}
	c.acknowledgeCommand(commandACK(0, 0))
	c.acknowledgeCommand(commandACK(0, 0))
	select {
	case e := <-done:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("matching ACK ignored")
	}
	if c.cmdAck.Load() != nil {
		t.Fatal("command ACK retained after completion")
	}
}
func TestControlACKWaitCanBeCanceled(t *testing.T) {
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()
	c := &Conn{Conn: client}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.WriteCommandContext(ctx, 0x1001, []byte("motor")) }()
	buffer := make([]byte, 512)
	if _, e := peer.Read(buffer); e != nil {
		t.Fatal(e)
	}
	cancel()
	select {
	case e := <-done:
		if !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled command kept waiting")
	}
	if c.cmdAck.Load() != nil {
		t.Fatal("canceled ACK retained")
	}
}
