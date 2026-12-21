package opcom

import (
	"bytes"
	"testing"
)

func TestEncode(t *testing.T) {
	tests := []struct {
		name    string
		payload []byte
		want    []byte
	}{
		{"ping", []byte{0x00}, []byte{0x01, 0x00, 0x00, 0x01}},
		{"id", []byte{0xab}, []byte{0x01, 0x00, 0xab, 0xac}},
		{"startup", []byte{0x20, 0x07}, []byte{0x02, 0x00, 0x20, 0x07, 0x29}},
		{"engine init", []byte{0x02, 0x81, 0x11, 0xf1, 0x81, 0x04}, []byte{0x06, 0x00, 0x02, 0x81, 0x11, 0xf1, 0x81, 0x04, 0x10}},
		{"engine request", []byte{0x01, 0x82, 0x11, 0xf1, 0x21, 0x01, 0xa6}, []byte{0x07, 0x00, 0x01, 0x82, 0x11, 0xf1, 0x21, 0x01, 0xa6, 0x54}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Encode(tt.payload)
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			if !bytes.Equal(got, tt.want) {
				t.Fatalf("Encode = % X, want % X", got, tt.want)
			}
		})
	}
	if _, err := Encode(nil); err == nil {
		t.Fatal("Encode(nil) should fail")
	}
}

func TestParseFramesSingle(t *testing.T) {
	raw := []byte{0x0e, 0x00, 0xeb, 0x4f, 0x49, 0x31, 0x32, 0x33, 0x34, 0x35, 0x36, 0x2d, 0x31, 0x32, 0x33, 0x34, 0xbd}
	frames, rest := ParseFrames(raw)
	if len(rest) != 0 {
		t.Fatalf("rest = % X", rest)
	}
	if len(frames) != 1 {
		t.Fatalf("frames = %d, want 1", len(frames))
	}
	f := frames[0]
	if f.N != 14 || !f.HeaderOK || !f.ChecksumOK {
		t.Fatalf("bad frame: %+v", f)
	}
	if string(f.Payload[1:]) != "OI123456-1234" {
		t.Fatalf("payload = %q", f.Payload)
	}
}

func TestParseFramesSplitTwo(t *testing.T) {
	// 64-byte capture from opencom README: ACK frame + 55-byte ECU data frame.
	raw := []byte{
		3, 0, 65, 130, 0, 198,
		55, 0, 251, 178, 241, 17, 97, 1, 3, 5, 5, 224, 1, 5, 33, 84, 140, 0, 105, 115, 165, 127, 23, 9, 10, 0, 0, 0, 0, 33, 0, 0, 49, 40, 3, 81, 81, 110, 128, 18, 130, 115, 0, 146, 0, 0, 66, 76, 128, 52, 162, 0, 0, 0, 1, 38, 229, 252,
	}
	frames, rest := ParseFrames(raw)
	if len(rest) != 0 || len(frames) != 2 {
		t.Fatalf("frames=%d rest=% X", len(frames), rest)
	}
	if frames[0].N != 3 || !frames[0].ChecksumOK || !bytes.Equal(frames[0].Payload, []byte{0x41, 0x82, 0x00}) {
		t.Fatalf("first frame: %+v", frames[0])
	}
	if frames[1].N != 55 || !frames[1].ChecksumOK {
		t.Fatalf("second frame: N=%d csOK=%v", frames[1].N, frames[1].ChecksumOK)
	}
}

func TestParseFramesErrorsAndRest(t *testing.T) {
	// truncated frame stays in rest
	frames, rest := ParseFrames([]byte{0x03, 0x00, 0x41})
	if len(frames) != 0 || !bytes.Equal(rest, []byte{0x03, 0x00, 0x41}) {
		t.Fatalf("frames=%d rest=% X", len(frames), rest)
	}
	// bad checksum is reported, not hidden
	frames, _ = ParseFrames([]byte{0x03, 0x00, 0x7f, 0x7f, 0x00, 0x00})
	if len(frames) != 1 || frames[0].ChecksumOK {
		t.Fatalf("expected bad checksum: %+v", frames)
	}
}

func TestParseHex(t *testing.T) {
	got, err := ParseHex("0x01, 0x00:AB-ac_07")
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{0x01, 0x00, 0xab, 0xac, 0x07}
	if !bytes.Equal(got, want) {
		t.Fatalf("got % X, want % X", got, want)
	}
	for _, bad := range []string{"0G", "abc", "x12"} {
		if _, err := ParseHex(bad); err == nil {
			t.Fatalf("ParseHex(%q) should fail", bad)
		}
	}
}
