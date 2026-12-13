//go:build ignore

// Build the synthetic LoROM input for this example. No game files are needed.
package main

import (
	"encoding/binary"
	"log"
	"os"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: go run mkrom.go OUTPUT")
	}
	image := make([]byte, 32*1024)
	copy(image, []byte{
		0xa5, 0x20, // LDA $20
		0x18,       // CLC
		0x69, 0x01, // ADC #$01
		0x85, 0x20, // STA $20
		0x60, // RTS
	})
	header := image[0x7fc0:]
	copy(header, "SNESRECOMP COUNTER   ")
	header[0x15] = 0x20 // LoROM
	header[0x17] = 5    // 32 KiB
	header[0x19] = 1    // NTSC
	binary.LittleEndian.PutUint16(header[0x3c:], 0x8000)
	// Each checksum byte and its complement add up to 255.
	sum := uint16(2 * 255)
	for _, b := range image {
		sum += uint16(b)
	}
	binary.LittleEndian.PutUint16(header[0x1c:], ^sum)
	binary.LittleEndian.PutUint16(header[0x1e:], sum)
	if err := os.WriteFile(os.Args[1], image, 0o644); err != nil {
		log.Fatal(err)
	}
}
