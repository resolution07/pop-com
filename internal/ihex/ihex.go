package ihex

import (
	"bufio"
	"encoding/hex"
	"fmt"
	"io"
	"sort"
	"strings"
)

// Image is a sparse byte-addressed memory image loaded from Intel HEX.
type Image struct {
	bytes map[uint32]byte
}

func NewImage() *Image {
	return &Image{bytes: make(map[uint32]byte)}
}

func (im *Image) Set(addr uint32, b byte) {
	im.bytes[addr] = b
}

func (im *Image) Get(addr uint32) (byte, bool) {
	b, ok := im.bytes[addr]
	return b, ok
}

func (im *Image) Put(addr uint32, data []byte) {
	for i, b := range data {
		im.bytes[addr+uint32(i)] = b
	}
}

func (im *Image) Len() int {
	return len(im.bytes)
}

// Region returns length bytes starting at addr; bytes missing from the image are filled with fill.
func (im *Image) Region(addr uint32, length int, fill byte) []byte {
	out := make([]byte, length)
	for i := range out {
		if b, ok := im.bytes[addr+uint32(i)]; ok {
			out[i] = b
		} else {
			out[i] = fill
		}
	}
	return out
}

// HasNonFF reports whether any byte in [addr, addr+length) is present and not 0xFF.
func (im *Image) HasNonFF(addr uint32, length int) bool {
	for i := 0; i < length; i++ {
		if b, ok := im.bytes[addr+uint32(i)]; ok && b != 0xFF {
			return true
		}
	}
	return false
}

// Parse decodes Intel HEX data into a sparse image.
func Parse(data []byte) (*Image, error) {
	img := NewImage()
	upper := uint32(0)
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, ":") {
			return nil, fmt.Errorf("line %d: record does not start with ':'", lineNo)
		}
		raw, err := hex.DecodeString(line[1:])
		if err != nil {
			return nil, fmt.Errorf("line %d: invalid hex: %w", lineNo, err)
		}
		if len(raw) < 5 {
			return nil, fmt.Errorf("line %d: record too short", lineNo)
		}
		n := int(raw[0])
		if len(raw) != n+5 {
			return nil, fmt.Errorf("line %d: record length mismatch", lineNo)
		}
		var sum byte
		for _, b := range raw {
			sum += b
		}
		if sum != 0 {
			return nil, fmt.Errorf("line %d: checksum mismatch", lineNo)
		}
		offset := uint32(raw[1])<<8 | uint32(raw[2])
		typ := raw[3]
		payload := raw[4 : 4+n]
		switch typ {
		case 0x00: // data
			addr := upper + offset
			img.Put(addr, payload)
		case 0x01: // end of file
			return img, nil
		case 0x02: // extended segment address
			if len(payload) != 2 {
				return nil, fmt.Errorf("line %d: bad type 02 record", lineNo)
			}
			upper = (uint32(payload[0])<<8 | uint32(payload[1])) << 4
		case 0x03, 0x05: // start address records: ignored
		case 0x04: // extended linear address
			if len(payload) != 2 {
				return nil, fmt.Errorf("line %d: bad type 04 record", lineNo)
			}
			upper = (uint32(payload[0])<<8 | uint32(payload[1])) << 16
		default:
			return nil, fmt.Errorf("line %d: unsupported record type 0x%02X", lineNo, typ)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return img, nil
}

type Segment struct {
	Addr uint32
	Data []byte
}

// Write encodes segments as Intel HEX (16 data bytes per record).
func Write(w io.Writer, segments []Segment) error {
	segs := make([]Segment, len(segments))
	copy(segs, segments)
	sort.Slice(segs, func(i, j int) bool { return segs[i].Addr < segs[j].Addr })

	writeRecord := func(addr uint16, typ byte, data []byte) error {
		n := len(data)
		rec := make([]byte, 0, n+5)
		rec = append(rec, byte(n), byte(addr>>8), byte(addr), typ)
		rec = append(rec, data...)
		var sum byte
		for _, b := range rec {
			sum += b
		}
		rec = append(rec, byte(-int8(sum)))
		_, err := fmt.Fprintf(w, ":%s\n", strings.ToUpper(hex.EncodeToString(rec)))
		return err
	}

	haveUpper := false
	var curUpper uint32
	for _, seg := range segs {
		for off := 0; off < len(seg.Data); {
			addr := seg.Addr + uint32(off)
			upper := addr >> 16
			low := uint32(addr & 0xFFFF)
			if !haveUpper || upper != curUpper {
				if err := writeRecord(0, 0x04, []byte{byte(upper >> 8), byte(upper)}); err != nil {
					return err
				}
				curUpper = upper
				haveUpper = true
			}
			n := len(seg.Data) - off
			if n > 16 {
				n = 16
			}
			if uint32(n) > 0x10000-low {
				n = int(0x10000 - low)
			}
			if err := writeRecord(uint16(low), 0x00, seg.Data[off:off+n]); err != nil {
				return err
			}
			off += n
		}
	}
	return writeRecord(0, 0x01, nil)
}
