package main

import (
	"flag"
	"fmt"
	"log"
	"time"

	"go.bug.st/serial"

	"pop-com/internal/opcom"
)

type probeCmd struct {
	label   string
	payload string
}

var commands = []probeCmd{
	{"ID адаптера", "ab"},
	{"AA", "aa"},
	{"74", "74"},
	{"Startup", "20 07"},
	{"ECU init (StartCommunication)", "02 81 11 f1 81 04"},
	{"ECU request (engine)", "01 82 11 f1 21 01 a6"},
}

func main() {
	portPath := flag.String("port", "/dev/ttyUSB0", "serial port")
	baud := flag.Int("baud", opcom.DefaultBaudRate, "baud rate")
	timeout := flag.Duration("timeout", 400*time.Millisecond, "read timeout per command")
	flag.Parse()

	port, err := serial.Open(*portPath, &serial.Mode{
		BaudRate: *baud,
		DataBits: 8,
		Parity:   serial.NoParity,
		StopBits: serial.OneStopBit,
	})
	if err != nil {
		log.Fatalf("open %s: %v", *portPath, err)
	}
	defer port.Close()
	_ = port.SetReadTimeout(20 * time.Millisecond)

	// Инициализация линий как в opencom/sniffed data.
	_ = port.SetRTS(true)
	_ = port.SetDTR(true)
	time.Sleep(100 * time.Millisecond)
	_ = port.SetRTS(true)
	_ = port.SetDTR(true)
	time.Sleep(200 * time.Millisecond)
	_ = port.ResetInputBuffer()

	for _, c := range commands {
		payload, err := opcom.ParseHex(c.payload)
		if err != nil {
			log.Printf("%s: %v", c.label, err)
			continue
		}
		frame, err := opcom.Encode(payload)
		if err != nil {
			log.Printf("%s: %v", c.label, err)
			continue
		}
		_ = port.ResetInputBuffer()
		for _, b := range frame {
			if _, err := port.Write([]byte{b}); err != nil {
				log.Printf("write: %v", err)
				return
			}
			_ = port.Drain()
		}

		start := time.Now()
		deadline := start.Add(*timeout)
		var quietDeadline time.Time
		var rx []byte
		buf := make([]byte, 512)
		for time.Now().Before(deadline) {
			if len(rx) > 0 && time.Now().After(quietDeadline) {
				break
			}
			n, err := port.Read(buf)
			if err != nil {
				log.Printf("read: %v", err)
				break
			}
			if n > 0 {
				rx = append(rx, buf[:n]...)
				quietDeadline = time.Now().Add(30 * time.Millisecond)
			}
		}

		fmt.Printf("%-30s TX % X\n", c.label, frame)
		if len(rx) == 0 {
			fmt.Printf("%-30s RX нет ответа (%v)\n", "", time.Since(start).Round(time.Millisecond))
		} else {
			frames, rest := opcom.ParseFrames(rx)
			for _, f := range frames {
				fmt.Printf("%-30s RX N=%d payload=% X cs=%02X ok=%v\n", "", f.N, f.Payload, f.Checksum, f.ChecksumOK)
			}
			if len(rest) > 0 {
				fmt.Printf("%-30s RX rest=% X\n", "", rest)
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
}
