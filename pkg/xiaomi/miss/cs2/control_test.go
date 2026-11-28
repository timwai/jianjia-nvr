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

// Exercise the relay worker and its real UDP ACK routing, including cancellation.
func TestRelayControlACKAndCancellation(t *testing.T) {
	socket, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	peer, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		socket.Close()
		t.Fatal(err)
	}
	defer peer.Close()
	c := &RelayConn{socket: socket, peer: peer.LocalAddr().(*net.UDPAddr).AddrPort(), done: make(chan struct{}), acks: make(chan uint16, 64), cmds: make(chan []byte, 32), packets: make(chan []byte, 128)}
	go c.worker()
	defer func() { c.Close(); <-c.done }()
	buffer := make([]byte, 2048)
	_ = peer.SetReadDeadline(time.Now().Add(2 * time.Second))
	done := make(chan error, 1)
	go func() { done <- c.WriteCommandContext(context.Background(), 0x1001, []byte("motor")) }()
	_, addr, err := peer.ReadFromUDPAddrPort(buffer)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = peer.WriteToUDPAddrPort(commandACK(2, 0), addr)
	_, _ = peer.WriteToUDPAddrPort(commandACK(0, 99), addr)
	select {
	case err := <-done:
		t.Fatal("unrelated relay ACK accepted", err)
	case <-time.After(10 * time.Millisecond):
	}
	_, _ = peer.WriteToUDPAddrPort(commandACK(0, 0), addr)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("matching relay ACK ignored")
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { done <- c.WriteCommandContext(ctx, 0x1001, []byte("motor")) }()
	if _, _, err = peer.ReadFromUDPAddrPort(buffer); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("relay cancellation kept waiting")
	}
	// Stop must still be able to use the connection after canceling a movement.
	go func() { done <- c.WriteCommandContext(context.Background(), 0x1001, []byte("stop")) }()
	if _, _, err = peer.ReadFromUDPAddrPort(buffer); err != nil {
		t.Fatal(err)
	}
	_, _ = peer.WriteToUDPAddrPort(commandACK(0, 2), addr)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("stop blocked after cancellation")
	}
}
