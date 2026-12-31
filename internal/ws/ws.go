// Package ws is a small server-side WebSocket implementation (RFC 6455),
// written on the standard library only (ADR-0003). It supports text and
// binary messages, fragmentation, ping/pong and the close handshake.
// Extensions (permessage-deflate) and subprotocols are not supported.
package ws

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// Opcodes.
const (
	OpContinuation = 0x0
	OpText         = 0x1
	OpBinary       = 0x2
	OpClose        = 0x8
	OpPing         = 0x9
	OpPong         = 0xA
)

// Close codes used by this package.
const (
	CloseNormal          = 1000
	CloseGoingAway       = 1001
	CloseProtocolError   = 1002
	CloseUnsupportedData = 1003
	CloseNoStatus        = 1005 // never sent on the wire
	CloseInvalidPayload  = 1007
	CloseMessageTooBig   = 1009
	CloseInternalError   = 1011
)

// DefaultMaxMessage is the largest message ReadMessage accepts by default.
const DefaultMaxMessage = 4 << 20

const acceptGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// CloseError is returned by ReadMessage when the peer closed the connection
// or a protocol error forced a close.
type CloseError struct {
	Code   int
	Reason string
}

func (e *CloseError) Error() string {
	return fmt.Sprintf("websocket closed: %d %s", e.Code, e.Reason)
}

// Conn is a WebSocket connection. ReadMessage must be called from one
// goroutine; WriteMessage and Close are safe for concurrent use.
type Conn struct {
	idle       time.Duration // see SetIdle
	rwc        net.Conn
	br         *bufio.Reader
	MaxMessage int

	closing   atomic.Bool // Close was called: a write that is stuck gives up
	wmu       sync.Mutex
	bw        *bufio.Writer
	closeSent bool
}

// AcceptKey computes Sec-WebSocket-Accept for a Sec-WebSocket-Key.
func AcceptKey(key string) string {
	h := sha1.Sum([]byte(key + acceptGUID))
	return base64.StdEncoding.EncodeToString(h[:])
}

// SameOrigin reports whether the request's Origin header matches its Host.
// Browsers always send Origin on WebSocket handshakes, so a missing Origin
// is rejected as well (protection against cross-site WebSocket hijacking).
func SameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return false
	}
	u, err := url.Parse(o)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

// Protocol is the subprotocol that Upgrade takes when it is offered.
const Protocol = "godbm"

// Upgrade performs the server handshake. checkOrigin decides whether the
// request's origin is allowed; nil means SameOrigin.
func Upgrade(w http.ResponseWriter, r *http.Request, checkOrigin func(*http.Request) bool) (*Conn, error) {
	fail := func(code int, msg string) (*Conn, error) {
		http.Error(w, msg, code)
		return nil, errors.New("ws: " + msg)
	}
	if r.Method != http.MethodGet {
		return fail(http.StatusMethodNotAllowed, "method not allowed")
	}
	if !headerHasToken(r.Header, "Connection", "upgrade") || !headerHasToken(r.Header, "Upgrade", "websocket") {
		return fail(http.StatusBadRequest, "not a websocket handshake")
	}
	if r.Header.Get("Sec-WebSocket-Version") != "13" {
		w.Header().Set("Sec-WebSocket-Version", "13")
		return fail(http.StatusUpgradeRequired, "unsupported websocket version")
	}
	key := r.Header.Get("Sec-WebSocket-Key")
	if k, err := base64.StdEncoding.DecodeString(key); err != nil || len(k) != 16 {
		return fail(http.StatusBadRequest, "bad Sec-WebSocket-Key")
	}
	if checkOrigin == nil {
		checkOrigin = SameOrigin
	}
	if !checkOrigin(r) {
		return fail(http.StatusForbidden, "origin not allowed")
	}
	rwc, brw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return fail(http.StatusInternalServerError, "hijack failed")
	}
	resp := "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " +
		AcceptKey(key) + "\r\n"
	// A browser that offers protocols closes the socket when none is taken.
	if headerHasToken(r.Header, "Sec-WebSocket-Protocol", Protocol) {
		resp += "Sec-WebSocket-Protocol: " + Protocol + "\r\n"
	}
	resp += "\r\n"
	if _, err := brw.WriteString(resp); err != nil {
		rwc.Close()
		return nil, fmt.Errorf("ws: write handshake: %w", err)
	}
	if err := brw.Flush(); err != nil {
		rwc.Close()
		return nil, fmt.Errorf("ws: write handshake: %w", err)
	}
	return newConn(rwc, brw.Reader, bufio.NewWriter(rwc)), nil
}

func newConn(rwc net.Conn, br *bufio.Reader, bw *bufio.Writer) *Conn {
	return &Conn{rwc: rwc, br: br, bw: bw, MaxMessage: DefaultMaxMessage}
}

func headerHasToken(h http.Header, name, token string) bool {
	for _, v := range h.Values(name) {
		for _, t := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(t), token) {
				return true
			}
		}
	}
	return false
}

// SetReadDeadline sets the deadline for ReadMessage.
func (c *Conn) SetReadDeadline(t time.Time) error { return c.rwc.SetReadDeadline(t) }

// SetIdle makes ReadMessage fail when the peer sends nothing at all for d.
// The pong of a peer that has nothing to say counts too.
func (c *Conn) SetIdle(d time.Duration) { c.idle = d }

// RemoteAddr returns the peer address.
func (c *Conn) RemoteAddr() net.Addr { return c.rwc.RemoteAddr() }

type header struct {
	fin    bool
	rsv    byte
	op     byte
	masked bool
	length uint64
	mask   [4]byte
}

func readHeader(r io.Reader) (header, error) {
	var h header
	var b [8]byte
	if _, err := io.ReadFull(r, b[:2]); err != nil {
		return h, err
	}
	h.fin = b[0]&0x80 != 0
	h.rsv = b[0] & 0x70
	h.op = b[0] & 0x0F
	h.masked = b[1]&0x80 != 0
	switch n := b[1] & 0x7F; n {
	case 126:
		if _, err := io.ReadFull(r, b[:2]); err != nil {
			return h, err
		}
		h.length = uint64(binary.BigEndian.Uint16(b[:2]))
	case 127:
		if _, err := io.ReadFull(r, b[:8]); err != nil {
			return h, err
		}
		h.length = binary.BigEndian.Uint64(b[:8])
	default:
		h.length = uint64(n)
	}
	if h.masked {
		if _, err := io.ReadFull(r, h.mask[:]); err != nil {
			return h, err
		}
	}
	return h, nil
}

// ReadMessage returns the next complete data message. Pings are answered
// and pongs dropped automatically. On a close frame or a protocol error it
// answers with a close frame and returns a *CloseError.
func (c *Conn) ReadMessage() (op int, data []byte, err error) {
	msgOp := -1
	var msg []byte
	for {
		if c.idle > 0 {
			c.rwc.SetReadDeadline(time.Now().Add(c.idle))
		}
		h, err := readHeader(c.br)
		if err != nil {
			return 0, nil, err
		}
		if h.rsv != 0 {
			return 0, nil, c.fail(CloseProtocolError, "reserved bits set")
		}
		if !h.masked {
			return 0, nil, c.fail(CloseProtocolError, "client frame not masked")
		}
		control := h.op&0x8 != 0
		switch {
		case control && h.op > OpPong, !control && h.op > OpBinary:
			return 0, nil, c.fail(CloseProtocolError, "unknown opcode")
		case control && (!h.fin || h.length > 125):
			return 0, nil, c.fail(CloseProtocolError, "bad control frame")
		}
		if !control && h.length > uint64(c.MaxMessage-len(msg)) {
			return 0, nil, c.fail(CloseMessageTooBig, "message too big")
		}
		payload := make([]byte, h.length)
		if _, err := io.ReadFull(c.br, payload); err != nil {
			return 0, nil, err
		}
		for i := range payload {
			payload[i] ^= h.mask[i&3]
		}

		switch h.op {
		case OpPing:
			if err := c.WriteMessage(OpPong, payload); err != nil {
				return 0, nil, err
			}
			continue
		case OpPong:
			continue
		case OpClose:
			return 0, nil, c.peerClosed(payload)
		case OpText, OpBinary:
			if msgOp != -1 {
				return 0, nil, c.fail(CloseProtocolError, "new message inside fragmented message")
			}
			msgOp = int(h.op)
		case OpContinuation:
			if msgOp == -1 {
				return 0, nil, c.fail(CloseProtocolError, "continuation without start")
			}
		}
		msg = append(msg, payload...)
		if h.fin {
			if msgOp == OpText && !utf8.Valid(msg) {
				return 0, nil, c.fail(CloseInvalidPayload, "invalid UTF-8")
			}
			return msgOp, msg, nil
		}
	}
}

func validCloseCode(code int) bool {
	switch {
	case code >= 1000 && code <= 1003, code >= 1007 && code <= 1011, code >= 3000 && code <= 4999:
		return true
	}
	return false
}

func (c *Conn) peerClosed(payload []byte) error {
	ce := &CloseError{Code: CloseNoStatus}
	switch {
	case len(payload) == 1:
		return c.fail(CloseProtocolError, "bad close payload")
	case len(payload) >= 2:
		ce.Code = int(binary.BigEndian.Uint16(payload[:2]))
		ce.Reason = string(payload[2:])
		if !validCloseCode(ce.Code) {
			return c.fail(CloseProtocolError, "bad close code")
		}
		if !utf8.Valid(payload[2:]) {
			return c.fail(CloseInvalidPayload, "invalid UTF-8 in close reason")
		}
	}
	echo := CloseNormal
	if ce.Code != CloseNoStatus {
		echo = ce.Code
	}
	c.writeClose(echo, "")
	c.rwc.Close()
	return ce
}

// fail sends a close frame for a protocol error and closes the connection.
func (c *Conn) fail(code int, reason string) error {
	c.writeClose(code, reason)
	c.rwc.Close()
	return &CloseError{Code: code, Reason: reason}
}

// WriteMessage sends one unfragmented frame.
func (c *Conn) WriteMessage(op int, data []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.closeSent {
		return errors.New("ws: connection closing")
	}
	if err := c.writeFrameLocked(op, data); err != nil {
		c.rwc.Close() // half a frame may be out; this also ends the reader
		return err
	}
	return nil
}

// A peer that takes nothing for writeStall is gone: a sleeping laptop, a
// dropped VPN. Without a limit the writer would hold its query, and the
// locks of its transaction, for as long as the system keeps the connection.
var writeStall = 60 * time.Second

const writeChunk = 64 << 10

func (c *Conn) write(b []byte) error {
	for len(b) > 0 {
		if !c.closing.Load() {
			c.rwc.SetWriteDeadline(time.Now().Add(writeStall))
		}
		n := min(len(b), writeChunk)
		if _, err := c.bw.Write(b[:n]); err != nil {
			return err
		}
		b = b[n:]
	}
	return nil
}

func (c *Conn) writeFrameLocked(op int, data []byte) error {
	var hdr [10]byte
	hdr[0] = 0x80 | byte(op)
	n := 2
	switch l := len(data); {
	case l <= 125:
		hdr[1] = byte(l)
	case l <= 0xFFFF:
		hdr[1] = 126
		binary.BigEndian.PutUint16(hdr[2:], uint16(l))
		n = 4
	default:
		hdr[1] = 127
		binary.BigEndian.PutUint64(hdr[2:], uint64(l))
		n = 10
	}
	if err := c.write(hdr[:n]); err != nil {
		return err
	}
	if err := c.write(data); err != nil {
		return err
	}
	return c.bw.Flush()
}

func (c *Conn) writeClose(code int, reason string) {
	c.closing.Store(true) // before the lock: a stuck writer has it
	c.rwc.SetWriteDeadline(time.Now().Add(5 * time.Second))
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.closeSent {
		return
	}
	c.closeSent = true
	if len(reason) > 123 {
		reason = reason[:123]
	}
	p := make([]byte, 2+len(reason))
	binary.BigEndian.PutUint16(p, uint16(code))
	copy(p[2:], reason)
	_ = c.writeFrameLocked(OpClose, p)
}

// Close sends a close frame and closes the connection.
func (c *Conn) Close(code int, reason string) error {
	c.writeClose(code, reason)
	return c.rwc.Close()
}
