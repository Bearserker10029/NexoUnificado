package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Cliente WebSocket mínimo (RFC 6455) solo con la biblioteca estándar. Solo
// lo necesita la edición en vivo de Collabora: mensajes de texto, ping/pong
// y cierre. Los mensajes binarios se descartan.

const (
	wsGUID        = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	wsMaxMessage  = 4 << 20
	wsOpText      = 0x1
	wsOpBinary    = 0x2
	wsOpClose     = 0x8
	wsOpPing      = 0x9
	wsOpPong      = 0xA
	wsOpContinue  = 0x0
	wsMaxHdrBytes = 16 << 10
)

var errWSClosed = errors.New("websocket cerrado")

type wsConn struct {
	conn   net.Conn
	reader *bufio.Reader
}

type wsDialOptions struct {
	// Host reemplaza la cabecera Host (por ejemplo, el nombre público detrás de un proxy).
	Host string
	// Origin se envía tal cual si no está vacío.
	Origin string
	// SkipTLSVerify desactiva la verificación del certificado (solo para redes internas).
	SkipTLSVerify bool
	Header        http.Header
}

func wsAccept(key string) string {
	sum := sha1.Sum([]byte(key + wsGUID))
	return base64.StdEncoding.EncodeToString(sum[:])
}

// wsDial abre la conexión y completa el handshake. raw es ws:// o wss://.
func wsDial(ctx context.Context, raw string, options wsDialOptions) (*wsConn, *http.Response, error) {
	target, err := url.Parse(raw)
	if err != nil {
		return nil, nil, err
	}
	var secure bool
	switch target.Scheme {
	case "ws":
	case "wss":
		secure = true
	default:
		return nil, nil, errors.New("esquema de websocket no soportado")
	}
	address := target.Host
	if target.Port() == "" {
		if secure {
			address = net.JoinHostPort(target.Hostname(), "443")
		} else {
			address = net.JoinHostPort(target.Hostname(), "80")
		}
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, nil, err
	}
	if secure {
		serverName := target.Hostname()
		if options.Host != "" {
			if host, _, splitErr := net.SplitHostPort(options.Host); splitErr == nil {
				serverName = host
			} else {
				serverName = options.Host
			}
		}
		config := &tls.Config{ServerName: serverName, MinVersion: tls.VersionTLS12, InsecureSkipVerify: options.SkipTLSVerify} //nolint:gosec // solo si la configuración lo pide
		tlsConn := tls.Client(conn, config)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			conn.Close()
			return nil, nil, err
		}
		conn = tlsConn
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	}

	keyBytes := make([]byte, 16)
	if _, err := rand.Read(keyBytes); err != nil {
		conn.Close()
		return nil, nil, err
	}
	key := base64.StdEncoding.EncodeToString(keyBytes)
	requestURI := target.RequestURI()
	host := target.Host
	if options.Host != "" {
		host = options.Host
	}
	var request strings.Builder
	fmt.Fprintf(&request, "GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n", requestURI, host, key)
	if options.Origin != "" {
		fmt.Fprintf(&request, "Origin: %s\r\n", options.Origin)
	}
	for name, values := range options.Header {
		for _, value := range values {
			if strings.ContainsAny(name+value, "\r\n") {
				conn.Close()
				return nil, nil, errors.New("cabecera inválida")
			}
			fmt.Fprintf(&request, "%s: %s\r\n", name, value)
		}
	}
	request.WriteString("\r\n")
	if _, err := io.WriteString(conn, request.String()); err != nil {
		conn.Close()
		return nil, nil, err
	}
	reader := bufio.NewReaderSize(conn, 32<<10)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodGet})
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	if response.StatusCode != http.StatusSwitchingProtocols {
		io.Copy(io.Discard, io.LimitReader(response.Body, wsMaxHdrBytes))
		response.Body.Close()
		conn.Close()
		return nil, response, fmt.Errorf("el servidor no aceptó el websocket (%d)", response.StatusCode)
	}
	if !strings.EqualFold(response.Header.Get("Upgrade"), "websocket") ||
		response.Header.Get("Sec-WebSocket-Accept") != wsAccept(key) {
		conn.Close()
		return nil, response, errors.New("respuesta de websocket inválida")
	}
	return &wsConn{conn: conn, reader: reader}, response, nil
}

func (c *wsConn) Close() error { return c.conn.Close() }

func (c *wsConn) setDeadline(t time.Time) { _ = c.conn.SetDeadline(t) }

// writeFrame envía un frame enmascarado (obligatorio para clientes).
func (c *wsConn) writeFrame(opcode byte, payload []byte) error {
	header := []byte{0x80 | opcode}
	switch n := len(payload); {
	case n < 126:
		header = append(header, 0x80|byte(n))
	case n <= 0xFFFF:
		header = append(header, 0x80|126, byte(n>>8), byte(n))
	default:
		header = append(header, 0x80|127)
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], uint64(n))
		header = append(header, size[:]...)
	}
	mask := make([]byte, 4)
	if _, err := rand.Read(mask); err != nil {
		return err
	}
	header = append(header, mask...)
	masked := make([]byte, len(payload))
	for i, b := range payload {
		masked[i] = b ^ mask[i%4]
	}
	if _, err := c.conn.Write(append(header, masked...)); err != nil {
		return err
	}
	return nil
}

// WriteText envía un mensaje de texto.
func (c *wsConn) WriteText(message string) error {
	return c.writeFrame(wsOpText, []byte(message))
}

// CloseGracefully envía el frame de cierre (1000) y cierra el socket.
func (c *wsConn) CloseGracefully() {
	_ = c.conn.SetWriteDeadline(time.Now().Add(time.Second))
	_ = c.writeFrame(wsOpClose, []byte{0x03, 0xE8})
	_ = c.conn.Close()
}

// ReadText devuelve el siguiente mensaje de texto. Responde a ping, ignora
// pong y binarios, y devuelve errWSClosed ante un cierre.
func (c *wsConn) ReadText() (string, error) {
	var message []byte
	collecting := false
	discarding := false
	for {
		first, err := c.reader.ReadByte()
		if err != nil {
			return "", err
		}
		second, err := c.reader.ReadByte()
		if err != nil {
			return "", err
		}
		final := first&0x80 != 0
		if first&0x70 != 0 {
			return "", errors.New("websocket: bits reservados")
		}
		opcode := first & 0x0F
		if second&0x80 != 0 {
			return "", errors.New("websocket: el servidor no debe enmascarar")
		}
		length := uint64(second & 0x7F)
		switch length {
		case 126:
			var buf [2]byte
			if _, err := io.ReadFull(c.reader, buf[:]); err != nil {
				return "", err
			}
			length = uint64(binary.BigEndian.Uint16(buf[:]))
		case 127:
			var buf [8]byte
			if _, err := io.ReadFull(c.reader, buf[:]); err != nil {
				return "", err
			}
			length = binary.BigEndian.Uint64(buf[:])
		}
		control := opcode&0x8 != 0
		if control && (!final || length > 125) {
			return "", errors.New("websocket: frame de control inválido")
		}
		if length > wsMaxMessage {
			return "", errors.New("websocket: mensaje demasiado grande")
		}
		payload := make([]byte, int(length))
		if _, err := io.ReadFull(c.reader, payload); err != nil {
			return "", err
		}
		switch opcode {
		case wsOpPing:
			if err := c.writeFrame(wsOpPong, payload); err != nil {
				return "", err
			}
			continue
		case wsOpPong:
			continue
		case wsOpClose:
			_ = c.writeFrame(wsOpClose, payload)
			return "", errWSClosed
		case wsOpText, wsOpBinary:
			if collecting {
				return "", errors.New("websocket: frame nuevo en medio de un mensaje")
			}
			collecting = true
			discarding = opcode == wsOpBinary
			message = message[:0]
		case wsOpContinue:
			if !collecting {
				return "", errors.New("websocket: continuación inesperada")
			}
		default:
			return "", errors.New("websocket: opcode desconocido")
		}
		if !discarding {
			if len(message)+len(payload) > wsMaxMessage {
				return "", errors.New("websocket: mensaje demasiado grande")
			}
			message = append(message, payload...)
		}
		if final {
			collecting = false
			if discarding {
				discarding = false
				continue
			}
			return string(message), nil
		}
	}
}
