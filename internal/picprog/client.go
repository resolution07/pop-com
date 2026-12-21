package picprog

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

var ErrTimeout = errors.New("timeout waiting for Arduino response")

// Client speaks the line-based protocol of programmer/arduino/icsp_uno.
type Client struct {
	rw      io.ReadWriter
	pending []byte
}

func NewClient(rw io.ReadWriter) *Client {
	return &Client{rw: rw}
}

func checksum(s string) byte {
	var cs byte
	for i := 0; i < len(s); i++ {
		cs ^= s[i]
	}
	return cs
}

func parseLine(line string) (string, bool) {
	star := strings.LastIndexByte(line, '*')
	if star < 0 || len(line)-star-1 != 2 {
		return "", false
	}
	var want int
	if _, err := fmt.Sscanf(line[star+1:], "%02X", &want); err != nil {
		return "", false
	}
	payload := line[:star]
	if checksum(payload) != byte(want) {
		return "", false
	}
	return payload, true
}

func (c *Client) send(payload string) error {
	_, err := fmt.Fprintf(c.rw, "%s*%02X\n", payload, checksum(payload))
	return err
}

func (c *Client) readLine(deadline time.Time) (string, error) {
	buf := make([]byte, 128)
	for {
		if idx := bytes.IndexByte(c.pending, '\n'); idx >= 0 {
			line := strings.TrimRight(string(c.pending[:idx]), "\r")
			c.pending = c.pending[idx+1:]
			return line, nil
		}
		if time.Now().After(deadline) {
			return "", ErrTimeout
		}
		n, err := c.rw.Read(buf)
		if err != nil {
			return "", err
		}
		if n > 0 {
			c.pending = append(c.pending, buf[:n]...)
			if len(c.pending) > 4096 {
				c.pending = c.pending[len(c.pending)-1024:]
			}
			continue
		}
		time.Sleep(1 * time.Millisecond)
	}
}

// Request sends one command line and waits for a valid response line.
func (c *Client) Request(cmd string, timeout time.Duration) (string, error) {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	if err := c.send(cmd); err != nil {
		return "", err
	}
	deadline := time.Now().Add(timeout)
	for {
		line, err := c.readLine(deadline)
		if err != nil {
			return "", err
		}
		if payload, ok := parseLine(line); ok {
			return payload, nil
		}
		// Ignore noise/bootloader garbage and malformed lines.
	}
}

func (c *Client) requestOK(cmd string, timeout time.Duration) error {
	resp, err := c.Request(cmd, timeout)
	if err != nil {
		return err
	}
	if resp != "OK" {
		return fmt.Errorf("arduino: %s", resp)
	}
	return nil
}

func (c *Client) Ping() error {
	resp, err := c.Request("PING", 400*time.Millisecond)
	if err != nil {
		return err
	}
	if resp != "PONG" {
		return fmt.Errorf("unexpected PING response: %q", resp)
	}
	return nil
}

// WaitReady retries PING until the Arduino sketch responds or total timeout expires.
func (c *Client) WaitReady(total time.Duration) error {
	deadline := time.Now().Add(total)
	var lastErr error
	for time.Now().Before(deadline) {
		if err := c.Ping(); err == nil {
			return nil
		} else {
			lastErr = err
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("arduino not ready: %w", lastErr)
}

func (c *Client) Enter() error {
	return c.requestOK("ENTER", 2*time.Second)
}

func (c *Client) Exit() error {
	return c.requestOK("EXIT", 2*time.Second)
}

// EraseOption performs a bulk erase with the given option (0x80 = chip erase,
// 0x81 = data EEPROM erase, see DS39576C Table 3-1).
func (c *Client) EraseOption(option byte) error {
	cmd := "E"
	if option != 0x80 {
		cmd = fmt.Sprintf("E %02X", option)
	}
	return c.requestOK(cmd, 5*time.Second)
}

func (c *Client) Erase() error {
	return c.EraseOption(0x80)
}

// ReadMemory reads up to length bytes starting at addr (chunks of 64 bytes).
func (c *Client) ReadMemory(addr uint32, length int) ([]byte, error) {
	out := make([]byte, 0, length)
	for len(out) < length {
		chunk := length - len(out)
		if chunk > 64 {
			chunk = 64
		}
		cmd := fmt.Sprintf("R %06X %02X", addr+uint32(len(out)), chunk)
		resp, err := c.Request(cmd, 2*time.Second)
		if err != nil {
			return nil, fmt.Errorf("read %06X+%d: %w", addr+uint32(len(out)), chunk, err)
		}
		if !strings.HasPrefix(resp, "OK ") {
			return nil, fmt.Errorf("read %06X+%d: %s", addr+uint32(len(out)), chunk, resp)
		}
		data, err := hex.DecodeString(strings.TrimSpace(resp[3:]))
		if err != nil {
			return nil, fmt.Errorf("read %06X+%d: bad hex: %w", addr+uint32(len(out)), chunk, err)
		}
		if len(data) != chunk {
			return nil, fmt.Errorf("read %06X+%d: got %d bytes, want %d", addr+uint32(len(out)), chunk, len(data), chunk)
		}
		out = append(out, data...)
	}
	return out, nil
}

// WriteFlash writes code flash at an 8-byte aligned address; len(data) must be a multiple of 8.
func (c *Client) WriteFlash(addr uint32, data []byte) error {
	if len(data) == 0 || len(data)%8 != 0 || addr%8 != 0 {
		return fmt.Errorf("write flash: unaligned data: addr=%06X len=%d", addr, len(data))
	}
	for off := 0; off < len(data); {
		n := len(data) - off
		if n > 64 {
			n = 64
		}
		cmd := fmt.Sprintf("W %06X %02X %s", addr+uint32(off), n, strings.ToUpper(hex.EncodeToString(data[off:off+n])))
		if err := c.requestOK(cmd, 3*time.Second); err != nil {
			return fmt.Errorf("write flash %06X+%d: %w", addr+uint32(off), n, err)
		}
		off += n
	}
	return nil
}

// WriteConfig writes configuration bytes starting at 0x300000..0x30000D (max 14 bytes).
func (c *Client) WriteConfig(addr uint32, data []byte) error {
	if len(data) == 0 || len(data) > 14 {
		return fmt.Errorf("write config: bad length %d", len(data))
	}
	cmd := fmt.Sprintf("C %06X %s", addr, strings.ToUpper(hex.EncodeToString(data)))
	return c.requestOK(cmd, 3*time.Second)
}

// WriteID writes all 8 ID bytes at 0x200000..0x200007.
func (c *Client) WriteID(data []byte) error {
	if len(data) != 8 {
		return fmt.Errorf("write ID: need 8 bytes, got %d", len(data))
	}
	cmd := fmt.Sprintf("I %s", strings.ToUpper(hex.EncodeToString(data)))
	return c.requestOK(cmd, 3*time.Second)
}

// WriteEEPROM writes data EEPROM bytes starting at 8-bit address addr (max 16 bytes per call).
func (c *Client) WriteEEPROM(addr byte, data []byte) error {
	if len(data) == 0 || len(data) > 16 {
		return fmt.Errorf("write EEPROM: bad length %d", len(data))
	}
	cmd := fmt.Sprintf("P %02X %s", addr, strings.ToUpper(hex.EncodeToString(data)))
	return c.requestOK(cmd, 3*time.Second)
}
