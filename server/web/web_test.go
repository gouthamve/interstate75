package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/gouthamve/interstate75/server/device"
)

func call(t *testing.T, method, url string, body []byte, wantStatus int, out any) {
	t.Helper()
	req, _ := http.NewRequest(method, url, bytes.NewReader(body))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	if res.StatusCode != wantStatus {
		t.Fatalf("%s %s: status %d, want %d: %s", method, url, res.StatusCode, wantStatus, data)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			t.Fatalf("%s %s: %v: %s", method, url, err, data)
		}
	}
}

func TestAPI(t *testing.T) {
	m, err := device.NewManager(device.Options{Dir: t.TempDir(), FPS: 20})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(Handler(m))
	defer srv.Close()

	var page []byte
	res, _ := http.Get(srv.URL + "/")
	page, _ = io.ReadAll(res.Body)
	if !strings.Contains(string(page), "<title>Matrix</title>") {
		t.Error("control page not served")
	}
	var shows struct {
		Shows []device.Show
		Error string
	}
	call(t, "GET", srv.URL+"/api/shows", nil, 200, &shows)
	if len(shows.Shows) != 8 || shows.Shows[0] != (device.Show{Name: "fire", Label: "Fireplace", App: "fire"}) || shows.Error != "" {
		t.Errorf("shows %+v", shows)
	}

	var list []description
	call(t, "GET", srv.URL+"/api/devices", nil, 200, &list)
	if len(list) != 0 {
		t.Fatalf("panels before any were added: %v", list)
	}
	var d description
	call(t, "POST", srv.URL+"/api/devices", []byte(`{"name":"Desk","width":128,"height":64}`), 200, &d)
	if d.Name != "Desk" || d.Width != 128 || d.Height != 64 || !d.Virtual || d.Pin != "fire" {
		t.Fatalf("created %+v", d)
	}
	call(t, "POST", srv.URL+"/api/devices", []byte(`{"name":"Bad","width":0,"height":64}`), 400, nil)
	base := srv.URL + "/api/devices/" + d.ID

	call(t, "POST", base+"/state", []byte(`{"pin":"rain","brightness":80,"name":"Shelf"}`), 200, &d)
	if d.Pin != "rain" || d.Brightness != 80 || d.Name != "Shelf" || d.Speed != 1 {
		t.Errorf("after update %+v", d)
	}
	call(t, "POST", base+"/state", []byte(`{"pin":"nope"}`), 400, nil)
	call(t, "POST", base+"/state", []byte(`{"pin":""}`), 200, &d)
	if d.Pin != "" {
		t.Errorf("unpinned, but pin is %q", d.Pin)
	}
	call(t, "GET", srv.URL+"/api/devices/missing/state", nil, 404, nil)

	// Preview: a frame is the size line plus three bytes a pixel.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(base, "http")+"/preview", nil)
	if err != nil {
		t.Fatal(err)
	}
	ws.SetReadLimit(1 << 20)
	_, frame, err := ws.Read(ctx)
	if err != nil || len(frame) != 4+128*64*3 || frame[0] != 128 || frame[2] != 64 {
		t.Fatalf("preview frame: %d bytes, %v", len(frame), err)
	}
	ws.CloseNow()

	gif, err := os.ReadFile("../../media/campfire-128.gif")
	if err != nil {
		t.Fatal(err)
	}
	// Uploads belong to screens, and only to screens of the right app.
	screens := srv.URL + "/api/screens/"
	call(t, "POST", screens+"gif/gif", gif, 200, nil)
	call(t, "POST", screens+"gif/gif", []byte("junk"), 400, nil)
	call(t, "POST", screens+"clock/gif", gif, 404, nil)
	call(t, "POST", screens+"nope/gif", gif, 404, nil)
	call(t, "POST", base+"/state", []byte(`{"pin":"gif"}`), 200, nil)
	for began := time.Now(); m.Get(d.ID).Showing().Screen != "gif"; time.Sleep(20 * time.Millisecond) {
		if time.Since(began) > 3*time.Second {
			t.Fatalf("showing %+v after pinning the GIF", m.Get(d.ID).Showing())
		}
	}
	call(t, "GET", base+"/state", nil, 200, &d)
	if d.Showing.Screen != "gif" || d.Showing.Why != "pinned" {
		t.Errorf("state reports %+v", d.Showing)
	}

	var pics struct{ Pics []string }
	call(t, "POST", screens+"pics/pics", gif, 200, &pics)
	call(t, "POST", screens+"pics/pics", gif, 200, &pics)
	if len(pics.Pics) != 2 {
		t.Fatalf("pics %v", pics.Pics)
	}
	res, _ = http.Get(screens + "pics/pics/" + pics.Pics[0])
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/png" {
		t.Errorf("fetching a picture: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	call(t, "GET", screens+"pics/pics/..%2F..%2Fdevices.json", nil, 404, nil)
	call(t, "DELETE", screens+"pics/pics/"+pics.Pics[0], nil, 200, &pics)
	if len(pics.Pics) != 1 {
		t.Errorf("after removing one: %v", pics.Pics)
	}
	call(t, "DELETE", screens+"pics/pics", nil, 200, &pics)
	if len(pics.Pics) != 0 {
		t.Errorf("after removing all: %v", pics.Pics)
	}

	// On to the rotation's next screen.
	call(t, "POST", base+"/next", nil, 204, nil)
	call(t, "POST", srv.URL+"/api/devices/nope/next", nil, 404, nil)

	// A notice takes the panel over, then gives it back.
	call(t, "POST", base+"/notify", []byte(`{"text":"Doorbell","seconds":1}`), 200, nil)
	showing := func(why string) {
		t.Helper()
		for began := time.Now(); m.Get(d.ID).Showing().Why != why; time.Sleep(20 * time.Millisecond) {
			if time.Since(began) > 3*time.Second {
				t.Fatalf("showing %+v, want %s", m.Get(d.ID).Showing(), why)
			}
		}
	}
	showing("notice")
	showing("pinned")
	var sent struct{ Panels int }
	call(t, "POST", srv.URL+"/api/notify", []byte(`{"text":"All","as":"overlay","color":"#ff0000"}`), 200, &sent)
	if sent.Panels != 1 {
		t.Errorf("notice sent to %d panels", sent.Panels)
	}
	for _, bad := range []string{`{}`, `{"text":"x","seconds":0}`, `{"text":"x","as":"loud"}`, `{"text":"x","color":"red"}`, `nonsense`} {
		call(t, "POST", base+"/notify", []byte(bad), 400, nil)
	}

	call(t, "DELETE", base, nil, 200, &list)
	if len(list) != 0 {
		t.Errorf("after removing the panel: %v", list)
	}
}
