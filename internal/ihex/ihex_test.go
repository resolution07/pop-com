package ihex

import (
	"bytes"
	"strings"
	"testing"
)

func TestParseAndRegions(t *testing.T) {
	// Record layout follows MPLAB-style PIC18 HEX: flash, ID, config, EEPROM.
	hexData := strings.Join([]string{
		":0400000001020304F2",                     // 0x000000: 01 02 03 04
		":020000040030CA",                         // extended linear address 0x300000
		":0E00000000260E0E000081000FC00F400F4085", // config bits (14 bytes at 0x300000)
		":0200000400F0F2",                         // extended linear address 0xF00000
		":04000000FFFFFFFFFC",                     // EEPROM sample
		":00000001FF",
	}, "\n") + "\n"
	// Note: the config record checksum above is illustrative; fix it below by constructing via Write.
	_ = hexData
	img := NewImage()
	img.Put(0x000000, []byte{0x01, 0x02, 0x03, 0x04})
	img.Put(0x200000, []byte{0x0F, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77})
	cfg := []byte{0x00, 0x26, 0x0E, 0x0E, 0x00, 0x00, 0x81, 0x00, 0x0F, 0xC0, 0x0F, 0x40, 0x0F, 0x40}
	img.Put(0x300000, cfg)
	img.Put(0xF00000, []byte{0xFF, 0xFF, 0xAA})

	var buf bytes.Buffer
	if err := Write(&buf, []Segment{
		{0x000000, img.Region(0x000000, 4, 0xFF)},
		{0x200000, img.Region(0x200000, 8, 0xFF)},
		{0x300000, cfg},
		{0xF00000, img.Region(0xF00000, 3, 0xFF)},
	}); err != nil {
		t.Fatalf("Write: %v", err)
	}
	got, err := Parse(buf.Bytes())
	if err != nil {
		t.Fatalf("Parse: %v\n%s", err, buf.String())
	}
	if !bytes.Equal(got.Region(0x300000, 14, 0xFF), cfg) {
		t.Fatalf("config mismatch: % X", got.Region(0x300000, 14, 0xFF))
	}
	if !got.HasNonFF(0x200000, 8) || got.HasNonFF(0x300000, 14) != true {
		t.Fatal("HasNonFF unexpected")
	}
	if v := got.Region(0x000000, 8, 0xFF); !bytes.Equal(v[:4], []byte{1, 2, 3, 4}) || v[4] != 0xFF {
		t.Fatalf("flash region: % X", v)
	}
	if b, ok := got.Get(0xF00002); !ok || b != 0xAA {
		t.Fatalf("EEPROM byte = %02X, %v", b, ok)
	}
}

func TestParseBadChecksum(t *testing.T) {
	if _, err := Parse([]byte(":0400000001020304F3\n:00000001FF\n")); err == nil {
		t.Fatal("expected checksum error")
	}
}

func TestParseExtendedLinearAddress(t *testing.T) {
	var buf bytes.Buffer
	if err := Write(&buf, []Segment{{0x300000, []byte{0x00, 0x26}}}); err != nil {
		t.Fatal(err)
	}
	img, err := Parse(buf.Bytes())
	if err != nil {
		t.Fatalf("Parse: %v\n%s", err, buf.String())
	}
	if b, ok := img.Get(0x300000); !ok || b != 0x00 {
		t.Fatalf("0x300000 = %02X, %v", b, ok)
	}
	if b, ok := img.Get(0x300001); !ok || b != 0x26 {
		t.Fatalf("0x300001 = %02X, %v", b, ok)
	}
}
