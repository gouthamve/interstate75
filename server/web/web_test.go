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
	m, err := device.NewManager(t.TempDir(), 20, false)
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
	var appList []map[string]string
	call(t, "GET", srv.URL+"/api/apps", nil, 200, &appList)
	if len(appList) < 6 || appList[0]["name"] != "fire" || appList[0]["label"] != "Fireplace" {
		t.Errorf("apps %v", appList)
	}

	var list []description
	call(t, "GET", srv.URL+"/api/devices", nil, 200, &list)
	if len(list) != 0 {
		t.Fatalf("panels before any were added: %v", list)
	}
	var d description
	call(t, "POST", srv.URL+"/api/devices", []byte(`{"name":"Desk","width":128,"height":64}`), 200, &d)
	if d.Name != "Desk" || d.Width != 128 || d.Height != 64 || !d.Virtual || d.Effect != "fire" {
		t.Fatalf("created %+v", d)
	}
	call(t, "POST", srv.URL+"/api/devices", []byte(`{"name":"Bad","width":0,"height":64}`), 400, nil)
	base := srv.URL + "/api/devices/" + d.ID

	call(t, "POST", base+"/state", []byte(`{"effect":"rain","brightness":80,"name":"Shelf"}`), 200, &d)
	if d.Effect != "rain" || d.Brightness != 80 || d.Name != "Shelf" || d.Speed != 1 {
		t.Errorf("after update %+v", d)
	}
	call(t, "POST", base+"/state", []byte(`{"effect":"nope"}`), 400, nil)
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
	call(t, "POST", base+"/gif", gif, 200, &d)
	if d.Effect != "gif" {
		t.Errorf("after GIF upload the panel shows %q", d.Effect)
	}
	call(t, "POST", base+"/gif", []byte("junk"), 400, nil)

	var pics struct{ Pics []string }
	call(t, "POST", base+"/pics", gif, 200, &pics)
	call(t, "POST", base+"/pics", gif, 200, &pics)
	if len(pics.Pics) != 2 {
		t.Fatalf("pics %v", pics.Pics)
	}
	res, _ = http.Get(base + "/pics/" + pics.Pics[0])
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/png" {
		t.Errorf("fetching a picture: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	call(t, "GET", base+"/pics/..%2F..%2Fdevices.json", nil, 404, nil)
	call(t, "DELETE", base+"/pics/"+pics.Pics[0], nil, 200, &pics)
	if len(pics.Pics) != 1 {
		t.Errorf("after removing one: %v", pics.Pics)
	}
	call(t, "DELETE", base+"/pics", nil, 200, &pics)
	if len(pics.Pics) != 0 {
		t.Errorf("after removing all: %v", pics.Pics)
	}

	call(t, "DELETE", base, nil, 200, &list)
	if len(list) != 0 {
		t.Errorf("after removing the panel: %v", list)
	}
}
