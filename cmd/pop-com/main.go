package main

import (
	"fmt"
	"log"
	"time"

	"go.bug.st/serial"
)

func main() {
	port, err := serial.Open("/dev/ttyUSB0", &serial.Mode{
		BaudRate: 500000,
		DataBits: 8,
		Parity:   serial.NoParity,
		StopBits: serial.OneStopBit,
	})
	if err != nil {
		log.Fatalf("Ошибка открытия порта: %v", err)
	}
	defer port.Close()

	_ = port.SetReadTimeout(500 * time.Millisecond)
	_ = port.ResetInputBuffer()

	// Базовый запрос версии / статуса интерфейса (команда 0x01, длина 0x0000, CS = 0x01)
	pingCmd := []byte{0x01, 0x00, 0x00, 0x01}

	if _, err := port.Write(pingCmd); err != nil {
		log.Fatalf("Ошибка записи: %v", err)
	}

	buf := make([]byte, 64)
	n, err := port.Read(buf)
	if err != nil {
		log.Fatalf("Ошибка чтения: %v", err)
	}

	fmt.Printf("Ответ PIC18F458 (%d байт): % X\n", n, buf[:n])
}
