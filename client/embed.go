// Package client holds the MicroPython thin client so the server can push it
// to boards over WiFi.
package client

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
)

//go:embed main.py display.py decode.py log.py
var fs embed.FS

// Names are sent in this order; main.py last, so an interrupted update
// leaves the old entry point in place.
var Names = []string{"log.py", "decode.py", "display.py", "main.py"}

// Version identifies the embedded files; a board reports the one it runs.
var Version = func() string {
	h := sha256.New()
	for _, name := range Names {
		h.Write([]byte(name))
		h.Write([]byte{0})
		h.Write(File(name))
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}()

func File(name string) []byte {
	data, err := fs.ReadFile(name)
	if err != nil {
		panic(err)
	}
	return data
}
