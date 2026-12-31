package ws

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAcceptKeyRFCExample(t *testing.T) {
	// RFC 6455 §1.3
	if got := AcceptKey("dGhlIHNhbXBsZSBub25jZQ=="); got != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
		t.Fatalf("AcceptKey = %s", got)
	}
}

// clientFrame builds a masked client frame.
func clientFrame(fin bool, op byte, payload []byte) []byte {
	var b bytes.Buffer
	b0 := op
	if fin {
		b0 |= 0x80
	}
	b.WriteByte(b0)
	switch l := len(payload); {
	case l <= 125:
		b.WriteByte(0x80 | byte(l))
	case l <= 0xFFFF:
		b.WriteByte(0x80 | 126)
		binary.Write(&b, binary.BigEndian, uint16(l))
	default:
		b.WriteByte(0x80 | 127)
		binary.Write(&b, binary.BigEndian, uint64(l))
	}
	mask := [4]byte{0x37, 0xfa, 0x21, 0x3d}
	b.Write(mask[:])
	for i, c := range payload {
		b.WriteByte(c ^ mask[i&3])
	}
	return b.Bytes()
}

// pipeConn returns a server Conn reading the given client bytes, and a
// reader for what the server writes back.
func pipeConn(t *testing.T, in []byte) (*Conn, *bufio.Reader) {
	t.Helper()
	srv, cli := net.Pipe()
	t.Cleanup(func() { srv.Close(); cli.Close() })
	go func() { cli.Write(in) }()
	out := bufio.NewReader(cli)
	return newConn(srv, bufio.NewReader(srv), bufio.NewWriter(srv)), out
}

// serverFrame reads one unmasked server frame.
func serverFrame(t *testing.T, r *bufio.Reader) (byte, []byte) {
	t.Helper()
	h, err := readHeader(r)
	if err != nil {
		t.Fatalf("read server frame: %v", err)
	}
	if h.masked {
		t.Fatal("server frame must not be masked")
	}
	p := make([]byte, h.length)
	io.ReadFull(r, p)
	return h.op, p
}

func TestReadRFCMaskedHello(t *testing.T) {
	// RFC 6455 §5.7: a single-frame masked text message "Hello".
	in := []byte{0x81, 0x85, 0x37, 0xfa, 0x21, 0x3d, 0x7f, 0x9f, 0x4d, 0x51, 0x58}
	c, _ := pipeConn(t, in)
	op, data, err := c.ReadMessage()
	if err != nil || op != OpText || string(data) != "Hello" {
		t.Fatalf("got %d %q %v", op, data, err)
	}
}

func TestFragmentedWithPingInBetween(t *testing.T) {
	var in []byte
	in = append(in, clientFrame(false, OpText, []byte("Hel"))...)
	in = append(in, clientFrame(true, OpPing, []byte("p"))...)
	in = append(in, clientFrame(true, OpContinuation, []byte("lo"))...)
	c, out := pipeConn(t, in)
	done := make(chan struct{})
	go func() {
		defer close(done)
		op, p := serverFrame(t, out)
		if op != OpPong || string(p) != "p" {
			t.Errorf("pong = %d %q", op, p)
		}
	}()
	op, data, err := c.ReadMessage()
	if err != nil || op != OpText || string(data) != "Hello" {
		t.Fatalf("got %d %q %v", op, data, err)
	}
	<-done
}

func TestLengths(t *testing.T) {
	for _, n := range []int{0, 125, 126, 65535, 65536, 200000} {
		payload := bytes.Repeat([]byte{'a'}, n)
		c, _ := pipeConn(t, clientFrame(true, OpBinary, payload))
		op, data, err := c.ReadMessage()
		if err != nil || op != OpBinary || len(data) != n {
			t.Fatalf("n=%d: got op=%d len=%d err=%v", n, op, len(data), err)
		}
	}
}

func TestProtocolErrors(t *testing.T) {
	unmasked := []byte{0x81, 0x02, 'h', 'i'}
	tests := []struct {
		name string
		in   []byte
		code int
		max  int
	}{
		{"unmasked", unmasked, CloseProtocolError, 0},
		{"rsv bit", append([]byte{0xC1}, clientFrame(true, OpText, []byte("x"))[1:]...), CloseProtocolError, 0},
		{"unknown opcode", clientFrame(true, 0x3, nil), CloseProtocolError, 0},
		{"fragmented ping", clientFrame(false, OpPing, nil), CloseProtocolError, 0},
		{"continuation first", clientFrame(true, OpContinuation, []byte("x")), CloseProtocolError, 0},
		{"bad utf8", clientFrame(true, OpText, []byte{0xff, 0xfe}), CloseInvalidPayload, 0},
		{"too big", clientFrame(true, OpText, bytes.Repeat([]byte{'a'}, 100)), CloseMessageTooBig, 50},
		{"bad close code", clientFrame(true, OpClose, []byte{0x03, 0xE7}), CloseProtocolError, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, out := pipeConn(t, tt.in)
			if tt.max > 0 {
				c.MaxMessage = tt.max
			}
			go func() { io.Copy(io.Discard, out) }()
			_, _, err := c.ReadMessage()
			var ce *CloseError
			if !errors.As(err, &ce) || ce.Code != tt.code {
				t.Fatalf("err = %v, want close %d", err, tt.code)
			}
		})
	}
}

func TestPeerCloseIsEchoed(t *testing.T) {
	c, out := pipeConn(t, clientFrame(true, OpClose, []byte{0x03, 0xE8, 'b', 'y', 'e'}))
	got := make(chan []byte, 1)
	go func() { _, p := serverFrame(t, out); got <- p }()
	_, _, err := c.ReadMessage()
	var ce *CloseError
	if !errors.As(err, &ce) || ce.Code != CloseNormal || ce.Reason != "bye" {
		t.Fatalf("err = %v", err)
	}
	if p := <-got; binary.BigEndian.Uint16(p) != CloseNormal {
		t.Fatalf("echo = %v", p)
	}
}

func TestUpgradeOverHTTP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := Upgrade(w, r, nil)
		if err != nil {
			return
		}
		op, data, err := c.ReadMessage()
		if err == nil {
			c.WriteMessage(op, append([]byte("echo:"), data...))
		}
		c.Close(CloseNormal, "")
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")

	handshake := func(origin string) (*bufio.Reader, net.Conn, string) {
		conn, err := net.Dial("tcp", host)
		if err != nil {
			t.Fatal(err)
		}
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		req := "GET / HTTP/1.1\r\nHost: " + host + "\r\nUpgrade: websocket\r\nConnection: keep-alive, Upgrade\r\n" +
			"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\nOrigin: " + origin + "\r\n\r\n"
		conn.Write([]byte(req))
		r := bufio.NewReader(conn)
		status, _ := r.ReadString('\n')
		return r, conn, status
	}

	r, conn, status := handshake("http://" + host)
	defer conn.Close()
	if !strings.Contains(status, "101") {
		t.Fatalf("status %q", status)
	}
	for {
		line, _ := r.ReadString('\n')
		if line == "\r\n" {
			break
		}
		if strings.HasPrefix(line, "Sec-WebSocket-Accept:") && !strings.Contains(line, "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=") {
			t.Fatalf("accept header %q", line)
		}
	}
	conn.Write(clientFrame(true, OpText, []byte("hi")))
	op, p := serverFrame(t, r)
	if op != OpText || string(p) != "echo:hi" {
		t.Fatalf("got %d %q", op, p)
	}

	_, conn2, status2 := handshake("http://evil.example")
	defer conn2.Close()
	if !strings.Contains(status2, "403") {
		t.Fatalf("foreign origin status %q, want 403", status2)
	}
}

func FuzzReadMessage(f *testing.F) {
	f.Add([]byte{0x81, 0x85, 0x37, 0xfa, 0x21, 0x3d, 0x7f, 0x9f, 0x4d, 0x51, 0x58})
	f.Add(clientFrame(false, OpText, []byte("a")))
	f.Add(clientFrame(true, OpClose, []byte{0x03, 0xE8}))
	f.Fuzz(func(t *testing.T, in []byte) {
		srv, cli := net.Pipe()
		defer srv.Close()
		defer cli.Close()
		go func() { cli.Write(in); cli.Close() }()
		go io.Copy(io.Discard, cli)
		c := newConn(srv, bufio.NewReader(srv), bufio.NewWriter(srv))
		c.MaxMessage = 1 << 16
		for i := 0; i < 8; i++ {
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
		}
	})
}

// A peer that stops reading must not hold the writer, nor Close.
func TestStuckPeer(t *testing.T) {
	old := writeStall
	writeStall = 50 * time.Millisecond
	defer func() { writeStall = old }()
	c, _ := pipeConn(t, nil) // nobody reads
	start := time.Now()
	if err := c.WriteMessage(OpText, make([]byte, 1<<20)); err == nil {
		t.Fatal("the write went through")
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("gave up after %v", d)
	}
	if _, _, err := c.ReadMessage(); err == nil {
		t.Error("the reader goes on")
	}
}

// A hidden page has nothing to say for hours; its browser answers the pings.
func TestPongKeepsTheSocket(t *testing.T) {
	a, b := net.Pipe()
	defer b.Close()
	c := newConn(a, bufio.NewReader(a), bufio.NewWriter(a))
	c.SetIdle(100 * time.Millisecond)
	go func() {
		for range 8 {
			b.Write(clientFrame(true, OpPong, nil))
			time.Sleep(40 * time.Millisecond)
		}
		b.Write(clientFrame(true, OpText, []byte("x")))
	}()
	if _, msg, err := c.ReadMessage(); err != nil || string(msg) != "x" {
		t.Fatalf("%q %v", msg, err)
	}
	if _, _, err := c.ReadMessage(); err == nil {
		t.Fatal("a silent peer was kept")
	}
}
