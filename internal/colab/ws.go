package colab

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	maxWSFrameBytes  = 16 << 20
	maxCapturedBytes = 256 << 10
	wsGUID           = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
)

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)

// wsConn is a minimal RFC 6455 client connection over TLS for Jupyter's channels WebSocket.
type wsConn struct {
	conn net.Conn
	br   *bufio.Reader
}

func dialWS(ctx context.Context, rawURL string, headers http.Header, dial func(context.Context, string, string) (net.Conn, error), baseTLS *tls.Config) (*wsConn, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "wss" || u.Hostname() == "" {
		return nil, errors.New("colab: websocket URL must use wss")
	}
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		port = "443"
	}
	rawConn, err := dial(ctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		return nil, err
	}
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: host}
	if baseTLS != nil {
		tlsCfg = baseTLS.Clone()
		if tlsCfg.ServerName == "" {
			tlsCfg.ServerName = host
		}
		if tlsCfg.MinVersion < tls.VersionTLS12 {
			tlsCfg.MinVersion = tls.VersionTLS12
		}
	}
	tc := tls.Client(rawConn, tlsCfg)
	if dl, ok := ctx.Deadline(); ok {
		_ = tc.SetDeadline(dl)
	} else {
		_ = tc.SetDeadline(time.Now().Add(15 * time.Second))
	}
	if err := tc.HandshakeContext(ctx); err != nil {
		tc.Close()
		return nil, fmt.Errorf("colab: websocket tls handshake: %w", err)
	}

	keyBytes := make([]byte, 16)
	if _, err := rand.Read(keyBytes); err != nil {
		tc.Close()
		return nil, err
	}
	secKey := base64.StdEncoding.EncodeToString(keyBytes)

	reqURI := u.RequestURI()
	var reqBuf strings.Builder
	fmt.Fprintf(&reqBuf, "GET %s HTTP/1.1\r\n", reqURI)
	fmt.Fprintf(&reqBuf, "Host: %s\r\n", u.Host)
	reqBuf.WriteString("Upgrade: websocket\r\n")
	reqBuf.WriteString("Connection: Upgrade\r\n")
	fmt.Fprintf(&reqBuf, "Sec-WebSocket-Key: %s\r\n", secKey)
	reqBuf.WriteString("Sec-WebSocket-Version: 13\r\n")
	for k, vals := range headers {
		for _, v := range vals {
			fmt.Fprintf(&reqBuf, "%s: %s\r\n", k, v)
		}
	}
	reqBuf.WriteString("\r\n")

	if _, err := io.WriteString(tc, reqBuf.String()); err != nil {
		tc.Close()
		return nil, fmt.Errorf("colab: websocket handshake write: %w", err)
	}
	br := bufio.NewReaderSize(tc, 32<<10)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		tc.Close()
		return nil, fmt.Errorf("colab: websocket handshake read: %w", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		tc.Close()
		return nil, fmt.Errorf("colab: websocket upgrade rejected with HTTP %d", resp.StatusCode)
	}
	sum := sha1.Sum([]byte(secKey + wsGUID))
	wantAccept := base64.StdEncoding.EncodeToString(sum[:])
	if !strings.EqualFold(strings.TrimSpace(resp.Header.Get("Sec-WebSocket-Accept")), wantAccept) {
		tc.Close()
		return nil, errors.New("colab: invalid Sec-WebSocket-Accept")
	}
	_ = tc.SetDeadline(time.Time{})
	return &wsConn{conn: tc, br: br}, nil
}

func (w *wsConn) Close() error {
	_ = w.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_ = w.writeFrame(0x8, nil)
	return w.conn.Close()
}

func (w *wsConn) writeText(s string) error {
	return w.writeFrame(0x1, []byte(s))
}

func (w *wsConn) writeFrame(opcode byte, payload []byte) error {
	var hdr [14]byte
	hdr[0] = 0x80 | (opcode & 0x0f) // FIN=1
	n := len(payload)
	pos := 2
	switch {
	case n < 126:
		hdr[1] = 0x80 | byte(n)
	case n <= 65535:
		hdr[1] = 0x80 | 126
		binary.BigEndian.PutUint16(hdr[2:4], uint16(n))
		pos = 4
	default:
		hdr[1] = 0x80 | 127
		binary.BigEndian.PutUint64(hdr[2:10], uint64(n))
		pos = 10
	}
	var mask [4]byte
	if _, err := rand.Read(mask[:]); err != nil {
		return err
	}
	copy(hdr[pos:pos+4], mask[:])
	pos += 4

	masked := make([]byte, n)
	for i := 0; i < n; i++ {
		masked[i] = payload[i] ^ mask[i&3]
	}
	if _, err := w.conn.Write(hdr[:pos]); err != nil {
		return err
	}
	if n > 0 {
		if _, err := w.conn.Write(masked); err != nil {
			return err
		}
	}
	return nil
}

func (w *wsConn) readMessage() (opcode byte, data []byte, err error) {
	var msgOp byte
	var full bytes.Buffer
	for {
		var h [2]byte
		if _, err := io.ReadFull(w.br, h[:]); err != nil {
			return 0, nil, err
		}
		fin := (h[0] & 0x80) != 0
		op := h[0] & 0x0f
		masked := (h[1] & 0x80) != 0
		length := uint64(h[1] & 0x7f)
		switch length {
		case 126:
			var ext [2]byte
			if _, err := io.ReadFull(w.br, ext[:]); err != nil {
				return 0, nil, err
			}
			length = uint64(binary.BigEndian.Uint16(ext[:]))
		case 127:
			var ext [8]byte
			if _, err := io.ReadFull(w.br, ext[:]); err != nil {
				return 0, nil, err
			}
			length = binary.BigEndian.Uint64(ext[:])
		}
		if length > maxWSFrameBytes || uint64(full.Len())+length > maxWSFrameBytes {
			return 0, nil, errors.New("colab: websocket frame exceeds size limit")
		}
		var mask [4]byte
		if masked {
			if _, err := io.ReadFull(w.br, mask[:]); err != nil {
				return 0, nil, err
			}
		}
		chunk := make([]byte, int(length))
		if length > 0 {
			if _, err := io.ReadFull(w.br, chunk); err != nil {
				return 0, nil, err
			}
		}
		if masked {
			for i := range chunk {
				chunk[i] ^= mask[i&3]
			}
		}
		switch op {
		case 0x8: // close
			return 0x8, nil, io.EOF
		case 0x9: // ping
			_ = w.writeFrame(0xA, chunk)
			continue
		case 0xA: // pong
			continue
		case 0x0: // continuation
			full.Write(chunk)
		default:
			msgOp = op
			full.Reset()
			full.Write(chunk)
		}
		if fin {
			return msgOp, full.Bytes(), nil
		}
	}
}

type jupyterHeader struct {
	MsgID   string `json:"msg_id"`
	Session string `json:"session"`
	User    string `json:"username"`
	Date    string `json:"date"`
	MsgType string `json:"msg_type"`
	Version string `json:"version"`
}

type jupyterMsg struct {
	Channel      string          `json:"channel"`
	Header       jupyterHeader   `json:"header"`
	ParentHeader jupyterHeader   `json:"parent_header"`
	Metadata     map[string]any  `json:"metadata"`
	Content      json.RawMessage `json:"content"`
}

func decodeJupyterFrame(opcode byte, raw []byte) (jupyterMsg, bool) {
	var msg jupyterMsg
	switch opcode {
	case 0x1:
		if err := json.Unmarshal(raw, &msg); err != nil {
			return jupyterMsg{}, false
		}
		return msg, true
	case 0x2:
		// Jupyter Default binary framing: uint32 nbufs, followed by nbufs uint32 big-endian offsets.
		// Buffer 0 contains the UTF-8 JSON envelope.
		if len(raw) < 8 {
			return jupyterMsg{}, false
		}
		nbufs := binary.BigEndian.Uint32(raw[0:4])
		hdrEnd := uint64(4) * (uint64(nbufs) + 1)
		if nbufs == 0 || uint64(len(raw)) < hdrEnd {
			return jupyterMsg{}, false
		}
		start := binary.BigEndian.Uint32(raw[4:8])
		end := uint32(len(raw))
		if nbufs >= 2 {
			end = binary.BigEndian.Uint32(raw[8:12])
		}
		if start > end || int(end) > len(raw) {
			return jupyterMsg{}, false
		}
		if err := json.Unmarshal(raw[start:end], &msg); err != nil {
			return jupyterMsg{}, false
		}
		return msg, true
	default:
		return jupyterMsg{}, false
	}
}

type capBuffer struct {
	buf       bytes.Buffer
	truncated bool
}

func (c *capBuffer) WriteString(s string) {
	if s == "" || c.truncated {
		return
	}
	rem := maxCapturedBytes - c.buf.Len()
	if rem <= 0 {
		c.truncated = true
		return
	}
	if len(s) > rem {
		c.buf.WriteString(s[:rem])
		c.truncated = true
		return
	}
	c.buf.WriteString(s)
}

func (c *capBuffer) String() string {
	if !c.truncated {
		return c.buf.String()
	}
	return c.buf.String() + "\n...[output truncated]..."
}

func stripANSI(s string) string {
	return ansiRe.ReplaceAllString(s, "")
}
