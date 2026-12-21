package opcom

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

const (
	DefaultBaudRate = 500000
	MaxPayloadLen   = 255
)

// Checksum returns the low byte of the sum of all bytes.
func Checksum(data []byte) byte {
	var sum byte
	for _, b := range data {
		sum += b
	}
	return sum
}

// Encode builds a request frame [N][0x00][payload...][checksum].
func Encode(payload []byte) ([]byte, error) {
	if len(payload) == 0 {
		return nil, errors.New("payload is empty")
	}
	if len(payload) > MaxPayloadLen {
		return nil, fmt.Errorf("payload too long: %d > %d", len(payload), MaxPayloadLen)
	}
	frame := make([]byte, 0, len(payload)+3)
	frame = append(frame, byte(len(payload)), 0x00)
	frame = append(frame, payload...)
	frame = append(frame, Checksum(frame))
	return frame, nil
}

// Frame is one decoded frame [N][0x00][payload N bytes][checksum].
type Frame struct {
	Raw        []byte
	N          int
	Payload    []byte
	Checksum   byte
	HeaderOK   bool
	ChecksumOK bool
}

// ParseFrames splits b into complete frames. Trailing incomplete bytes are returned as rest.
func ParseFrames(b []byte) (frames []Frame, rest []byte) {
	rem := b
	for len(rem) >= 3 {
		n := int(rem[0])
		total := n + 3
		if len(rem) < total {
			break
		}
		raw := rem[:total]
		f := Frame{
			Raw:        append([]byte(nil), raw...),
			N:          n,
			Payload:    append([]byte(nil), raw[2:2+n]...),
			Checksum:   raw[total-1],
			HeaderOK:   raw[1] == 0x00,
			ChecksumOK: Checksum(raw[:total-1]) == raw[total-1],
		}
		frames = append(frames, f)
		rem = rem[total:]
	}
	return frames, append([]byte(nil), rem...)
}

// ParseHex parses hex bytes with optional separators (spaces, commas, colons, dashes, underscores)
// and optional 0x prefixes.
func ParseHex(s string) ([]byte, error) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f', c >= 'A' && c <= 'F':
			b.WriteByte(c)
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == ',' || c == ':' || c == '-' || c == '_':
			// separator
		case c == 'x' || c == 'X':
			// "0x" prefix: drop the preceding '0' that was already written
			cur := b.String()
			if len(cur) > 0 && cur[len(cur)-1] == '0' {
				b.Reset()
				b.WriteString(cur[:len(cur)-1])
			} else {
				return nil, fmt.Errorf("unexpected %q", c)
			}
		default:
			return nil, fmt.Errorf("invalid hex character %q", c)
		}
	}
	clean := b.String()
	if clean == "" {
		return []byte{}, nil
	}
	if len(clean)%2 != 0 {
		return nil, fmt.Errorf("odd number of hex digits (%d)", len(clean))
	}
	out := make([]byte, len(clean)/2)
	if _, err := hex.Decode(out, []byte(clean)); err != nil {
		return nil, err
	}
	return out, nil
}
