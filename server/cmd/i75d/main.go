// i75d renders the pictures for LED matrix panels and streams them to the
// boards that drive them.
package main

import (
	"flag"
	"log"
	"net"
	"net/http"

	"github.com/gouthamve/interstate75/server/device"
	"github.com/gouthamve/interstate75/server/mqtt"
	"github.com/gouthamve/interstate75/server/web"
)

func main() {
	var (
		dataDir   = flag.String("data", "data", "directory for settings and uploads")
		config    = flag.String("config", "", "what the panels show (default: config.yaml in the data directory)")
		httpAddr  = flag.String("http", ":8075", "address of the control page")
		panelAddr = flag.String("panels", ":7575", "address the boards connect to")
		fps       = flag.Int("fps", 20, "frames drawn per second, 1-60")
		update    = flag.Bool("update", true, "send the firmware to boards running a different version")
		firmware  = flag.String("firmware", "", "firmware image (firmware/build/i75.bin) to keep boards updated to")
	)
	flag.Parse()
	if *fps < 1 || *fps > 60 {
		log.Fatal("-fps must be between 1 and 60")
	}

	m, err := device.NewManager(device.Options{Dir: *dataDir, Config: *config, FPS: *fps, Update: *update})
	if err != nil {
		log.Fatal(err)
	}
	if *firmware != "" {
		m.WatchFirmware(*firmware)
	}
	l, err := net.Listen("tcp", *panelAddr)
	if err != nil {
		log.Fatal(err)
	}
	go func() { log.Fatal(m.Serve(l)) }()
	go mqtt.Run(m)

	log.Printf("control page on %s, boards on %s", *httpAddr, *panelAddr)
	log.Fatal(http.ListenAndServe(*httpAddr, web.Handler(m)))
}
