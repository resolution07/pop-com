package main

import (
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"go.bug.st/serial"

	"pop-com/internal/ihex"
	"pop-com/internal/picprog"
)

const (
	flashBase = 0x000000
	flashSize = 0x8000 // 32 KB code flash of PIC18F458
	idBase    = 0x200000
	idSize    = 8
	eeBase    = 0xF00000
	eeSize    = 0x100
	cfgBase   = 0x300000
	cfgSize   = 14 // CONFIG1L..CONFIG7H (0x300000..0x30000D)
	devIDAddr = 0x3FFFFE
)

type options struct {
	arduino string
	opcom   string
	baud    int
}

type expectedImage struct {
	flash     []byte
	config    []byte
	id        []byte
	eeprom    []byte
	hasID     bool
	hasEEPROM bool
}

type session struct {
	arduino serial.Port
	client  *picprog.Client
	opcom   serial.Port
}

func usage() {
	fmt.Fprintf(os.Stderr, `picprog — HV ICSP programmer for PIC18F458 (OP-COM USB V2) via Arduino Uno

Usage:
  picprog <command> [flags]

Commands:
  info     read device ID and configuration bytes
  dump     read flash, ID, config, EEPROM and save to Intel HEX (-out)
  erase    bulk erase chip (0x80)
  flash    erase, write HEX (-hex) and verify (optional -backup before erase)
  verify   read device and compare with HEX (-hex)

Common flags:
  -arduino /dev/ttyACM0   Arduino Uno serial port
  -opcom   /dev/ttyUSB0   OP-COM port to hold open (keeps FTDI DTR/RTS asserted,
                          so the board's own reset transistors release MCLR/VPP).
                          Pass -opcom "" to disable.
  -baud    115200         Arduino serial baud rate
  -hex     FW159.hex      input Intel HEX (flash, ID, config, EEPROM)
  -out     dump.hex       output Intel HEX for dump
  -backup  backup.hex     save current device image before flashing
`)
}

func openHoldPort(path string) (serial.Port, error) {
	if path == "" {
		return nil, nil
	}
	p, err := serial.Open(path, &serial.Mode{
		BaudRate: 500000,
		DataBits: 8,
		Parity:   serial.NoParity,
		StopBits: serial.OneStopBit,
	})
	if err != nil {
		return nil, err
	}
	_ = p.SetReadTimeout(20 * time.Millisecond)
	// DTR/RTS deasserted -> board's NPN transistors pull PIC MCLR/VPP low (PIC in reset).
	if err := p.SetDTR(false); err != nil {
		_ = p.Close()
		return nil, err
	}
	if err := p.SetRTS(false); err != nil {
		_ = p.Close()
		return nil, err
	}
	return p, nil
}

func openSession(opts options) (*session, error) {
	op, err := openHoldPort(opts.opcom)
	if err != nil {
		return nil, fmt.Errorf("OP-COM port %q: %w (нужен для питания платы и управления MCLR; если не нужен, укажите -opcom \"\")", opts.opcom, err)
	}
	ap, err := serial.Open(opts.arduino, &serial.Mode{
		BaudRate: opts.baud,
		DataBits: 8,
		Parity:   serial.NoParity,
		StopBits: serial.OneStopBit,
	})
	if err != nil {
		if op != nil {
			_ = op.Close()
		}
		return nil, fmt.Errorf("Arduino port %q: %w", opts.arduino, err)
	}
	_ = ap.SetReadTimeout(20 * time.Millisecond)
	client := picprog.NewClient(ap)
	if err := client.WaitReady(6 * time.Second); err != nil {
		_ = ap.Close()
		if op != nil {
			_ = op.Close()
		}
		return nil, fmt.Errorf("Arduino %q: %w (загружен ли скетч programmer/arduino/icsp_uno/icsp_uno.ino?)", opts.arduino, err)
	}
	return &session{arduino: ap, client: client, opcom: op}, nil
}

func (s *session) close() {
	if s.arduino != nil {
		_ = s.arduino.Close()
	}
	if s.opcom != nil {
		_ = s.opcom.Close()
	}
}

func (s *session) begin() error {
	if s.opcom != nil {
		// Release the board's reset transistors before applying VPP.
		if err := s.opcom.SetDTR(true); err != nil {
			return fmt.Errorf("OP-COM SetDTR: %w", err)
		}
		if err := s.opcom.SetRTS(true); err != nil {
			return fmt.Errorf("OP-COM SetRTS: %w", err)
		}
		time.Sleep(15 * time.Millisecond)
	}
	if err := s.client.Enter(); err != nil {
		return fmt.Errorf("ENTER: %w", err)
	}
	return nil
}

func (s *session) end() {
	_ = s.client.Exit()
	if s.opcom != nil {
		// Hold the PIC in reset again until the next normal port open.
		_ = s.opcom.SetDTR(false)
		_ = s.opcom.SetRTS(false)
	}
}

func withSession(opts options, fn func(*session) error) error {
	s, err := openSession(opts)
	if err != nil {
		return err
	}
	defer s.close()
	if err := s.begin(); err != nil {
		return err
	}
	runErr := fn(s)
	s.end()
	return runErr
}

func checkDeviceID(c *picprog.Client) error {
	b, err := c.ReadMemory(devIDAddr, 2)
	if err != nil {
		return err
	}
	dev1, dev2 := b[0], b[1]
	fmt.Printf("Device ID: DEVID1=0x%02X DEVID2=0x%02X\n", dev1, dev2)
	if dev2 == 0x08 && (dev1&0xE0) == 0x60 {
		fmt.Println("  -> PIC18F458 detected")
		return nil
	}
	if dev1 == 0xFF && dev2 == 0xFF || dev1 == 0x00 && dev2 == 0x00 {
		return errors.New("PIC не отвечает (ID = FF FF / 00 00): проверь VDD 5В, VPP ~12В на MCLR/VPP (pin 18), PGC (pin 16), PGD (pin 17), GND и что скетч загружен")
	}
	return fmt.Errorf("неожиданный Device ID DEVID1=0x%02X DEVID2=0x%02X (для PIC18F458 ожидается DEVID2=0x08, DEVID1=011x xxxx)", dev1, dev2)
}

func loadHex(path string) (*expectedImage, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	img, err := ihex.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	exp := &expectedImage{
		flash:  img.Region(flashBase, flashSize, 0xFF),
		config: img.Region(cfgBase, cfgSize, 0xFF),
		id:     img.Region(idBase, idSize, 0xFF),
		eeprom: img.Region(eeBase, eeSize, 0xFF),
	}
	var missing []uint32
	for addr := uint32(cfgBase); addr < cfgBase+cfgSize; addr++ {
		if _, ok := img.Get(addr); !ok {
			missing = append(missing, addr)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%s: в HEX отсутствуют %d байт config (например 0x%06X); это не полный образ для PIC18F458", path, len(missing), missing[0])
	}
	exp.hasID = img.HasNonFF(idBase, idSize)
	exp.hasEEPROM = img.HasNonFF(eeBase, eeSize)
	return exp, nil
}

func allFF(b []byte) bool {
	for _, x := range b {
		if x != 0xFF {
			return false
		}
	}
	return true
}

func writeHexFile(path string, flash, id, config, eeprom []byte) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return ihex.Write(f, []ihex.Segment{
		{Addr: flashBase, Data: flash},
		{Addr: idBase, Data: id},
		{Addr: cfgBase, Data: config},
		{Addr: eeBase, Data: eeprom},
	})
}

func readAll(c *picprog.Client) (flash, id, config, eeprom []byte, err error) {
	if flash, err = c.ReadMemory(flashBase, flashSize); err != nil {
		return
	}
	if id, err = c.ReadMemory(idBase, idSize); err != nil {
		return
	}
	if config, err = c.ReadMemory(cfgBase, cfgSize); err != nil {
		return
	}
	eeprom, err = c.ReadMemory(eeBase, eeSize)
	return
}

func compareRegion(name string, base uint32, got, want []byte) int {
	mism := 0
	for i := range want {
		if i >= len(got) || got[i] != want[i] {
			if mism < 16 {
				var g byte
				if i < len(got) {
					g = got[i]
				}
				fmt.Printf("  %s mismatch at 0x%06X: read 0x%02X, want 0x%02X\n", name, base+uint32(i), g, want[i])
			}
			mism++
		}
	}
	if mism > 16 {
		fmt.Printf("  ... and %d more mismatches in %s\n", mism-16, name)
	}
	return mism
}

func readbackAndCompare(c *picprog.Client, exp *expectedImage) error {
	fmt.Println("verifying...")
	flash, err := c.ReadMemory(flashBase, flashSize)
	if err != nil {
		return err
	}
	config, err := c.ReadMemory(cfgBase, cfgSize)
	if err != nil {
		return err
	}
	mism := compareRegion("flash", flashBase, flash, exp.flash)
	mism += compareRegion("config", cfgBase, config, exp.config)
	checked := []string{"flash", "config"}

	if exp.hasID {
		id, err := c.ReadMemory(idBase, idSize)
		if err != nil {
			return err
		}
		mism += compareRegion("ID", idBase, id, exp.id)
		checked = append(checked, "ID")
	} else {
		fmt.Println("  ID: в HEX всё 0xFF — сравнение пропущено")
	}
	if exp.hasEEPROM {
		eeprom, err := c.ReadMemory(eeBase, eeSize)
		if err != nil {
			return err
		}
		mism += compareRegion("EEPROM", eeBase, eeprom, exp.eeprom)
		checked = append(checked, "EEPROM")
	} else {
		fmt.Println("  EEPROM: в HEX всё 0xFF — сравнение пропущено (существующий EEPROM не трогаем)")
	}
	if mism > 0 {
		return fmt.Errorf("verify failed: %d mismatches", mism)
	}
	fmt.Printf("verify OK: %v совпадают\n", checked)
	return nil
}

func cmdInfo(opts options) error {
	return withSession(opts, func(s *session) error {
		if err := checkDeviceID(s.client); err != nil {
			return err
		}
		cfg, err := s.client.ReadMemory(cfgBase, cfgSize)
		if err != nil {
			return err
		}
		fmt.Printf("config 0x300000..0x30000D: % X\n", cfg)
		return nil
	})
}

func cmdDump(opts options, out string) error {
	return withSession(opts, func(s *session) error {
		if err := checkDeviceID(s.client); err != nil {
			return err
		}
		fmt.Println("reading flash (32 KB), ID, config, EEPROM...")
		flash, id, config, eeprom, err := readAll(s.client)
		if err != nil {
			return err
		}
		if err := writeHexFile(out, flash, id, config, eeprom); err != nil {
			return err
		}
		sum := sha256.Sum256(flash)
		fmt.Printf("config: % X\n", config)
		fmt.Printf("ID:     % X\n", id)
		fmt.Printf("flash sha256: %x\n", sum)
		fmt.Printf("dump saved to %s\n", out)
		return nil
	})
}

func cmdErase(opts options) error {
	return withSession(opts, func(s *session) error {
		if err := checkDeviceID(s.client); err != nil {
			return err
		}
		fmt.Println("bulk erase chip (option 0x80)...")
		if err := s.client.Erase(); err != nil {
			return err
		}
		fmt.Println("erase OK")
		return nil
	})
}

func cmdVerify(opts options, hexPath string) error {
	exp, err := loadHex(hexPath)
	if err != nil {
		return err
	}
	fmt.Printf("HEX: %s (flash %d bytes, config %d bytes, ID non-FF=%v, EEPROM non-FF=%v)\n",
		hexPath, flashSize, cfgSize, exp.hasID, exp.hasEEPROM)
	return withSession(opts, func(s *session) error {
		if err := checkDeviceID(s.client); err != nil {
			return err
		}
		return readbackAndCompare(s.client, exp)
	})
}

func writeEEPROMImage(c *picprog.Client, ee []byte) error {
	for i := 0; i < len(ee); {
		if ee[i] == 0xFF {
			i++
			continue
		}
		start := i
		for i < len(ee) && ee[i] != 0xFF && i-start < 16 {
			i++
		}
		if err := c.WriteEEPROM(byte(start), ee[start:i]); err != nil {
			return fmt.Errorf("write EEPROM 0x%02X: %w", start, err)
		}
	}
	return nil
}

func cmdFlash(opts options, hexPath, backupPath string) error {
	exp, err := loadHex(hexPath)
	if err != nil {
		return err
	}
	fmt.Printf("HEX: %s (config % X; ID non-FF=%v; EEPROM non-FF=%v)\n",
		hexPath, exp.config, exp.hasID, exp.hasEEPROM)

	return withSession(opts, func(s *session) error {
		if err := checkDeviceID(s.client); err != nil {
			return err
		}
		if backupPath != "" {
			fmt.Println("reading current device for backup...")
			flash, id, config, eeprom, err := readAll(s.client)
			if err != nil {
				return fmt.Errorf("backup read: %w", err)
			}
			if err := writeHexFile(backupPath, flash, id, config, eeprom); err != nil {
				return fmt.Errorf("backup write: %w", err)
			}
			fmt.Printf("backup saved to %s\n", backupPath)
		}

		fmt.Println("bulk erase chip (option 0x80)...")
		if err := s.client.Erase(); err != nil {
			return fmt.Errorf("erase: %w", err)
		}
		if err := checkDeviceID(s.client); err != nil {
			return fmt.Errorf("after erase: %w", err)
		}
		if exp.hasEEPROM {
			fmt.Println("bulk erase data EEPROM (option 0x81)...")
			if err := s.client.EraseOption(0x81); err != nil {
				return fmt.Errorf("erase EEPROM: %w", err)
			}
		}

		// Write flash, skipping all-FF 64-byte chunks (already erased).
		chunksWritten := 0
		for off := 0; off < len(exp.flash); off += 64 {
			chunk := exp.flash[off : off+64]
			if allFF(chunk) {
				continue
			}
			if err := s.client.WriteFlash(flashBase+uint32(off), chunk); err != nil {
				return err
			}
			chunksWritten++
			if chunksWritten%16 == 0 {
				fmt.Fprintf(os.Stderr, "  flash: %d/%d bytes written\n", off+64, flashSize)
			}
		}
		fmt.Printf("flash written (%d chunks of 64 bytes)\n", chunksWritten)

		if exp.hasID {
			fmt.Println("writing ID locations...")
			if err := s.client.WriteID(exp.id); err != nil {
				return err
			}
		} else {
			fmt.Println("ID: всё 0xFF в HEX — запись пропущена")
		}
		if exp.hasEEPROM {
			fmt.Println("writing data EEPROM...")
			if err := writeEEPROMImage(s.client, exp.eeprom); err != nil {
				return err
			}
		} else {
			fmt.Println("EEPROM: всё 0xFF в HEX — запись пропущена")
		}

		fmt.Println("writing configuration bits...")
		if err := s.client.WriteConfig(cfgBase, exp.config); err != nil {
			return err
		}

		if err := readbackAndCompare(s.client, exp); err != nil {
			return err
		}
		fmt.Println("ГОТОВО: прошивка записана и проверена. Отключи провода программатора перед подключением к машине.")
		return nil
	})
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	cmd := os.Args[1]

	fs := flag.NewFlagSet("picprog "+cmd, flag.ExitOnError)
	arduino := fs.String("arduino", "/dev/ttyACM0", "Arduino Uno serial port")
	opcom := fs.String("opcom", "/dev/ttyUSB0", "OP-COM serial port to hold DTR/RTS asserted (empty to disable)")
	baud := fs.Int("baud", 115200, "Arduino serial baud rate")
	hexPath := fs.String("hex", "", "input Intel HEX firmware file")
	outPath := fs.String("out", "", "output Intel HEX file (dump)")
	backupPath := fs.String("backup", "", "save current device dump to this HEX file before flashing")
	_ = fs.Parse(os.Args[2:])

	opts := options{arduino: *arduino, opcom: *opcom, baud: *baud}
	var err error
	switch cmd {
	case "info":
		err = cmdInfo(opts)
	case "dump":
		if *outPath == "" {
			err = errors.New("dump: укажите -out file.hex")
		} else {
			err = cmdDump(opts, *outPath)
		}
	case "erase":
		err = cmdErase(opts)
	case "flash":
		if *hexPath == "" {
			err = errors.New("flash: укажите -hex FW159.hex (и желательно -backup backup.hex)")
		} else {
			err = cmdFlash(opts, *hexPath, *backupPath)
		}
	case "verify":
		if *hexPath == "" {
			err = errors.New("verify: укажите -hex FW159.hex")
		} else {
			err = cmdVerify(opts, *hexPath)
		}
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "ошибка:", err)
		os.Exit(1)
	}
}
