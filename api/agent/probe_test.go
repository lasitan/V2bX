package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestProbeAuthOK(t *testing.T) {
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		_, data, err := c.ReadMessage()
		if err != nil {
			return
		}
		var f Frame
		_ = json.Unmarshal(data, &f)
		if f.Type != TypeAuth {
			t.Errorf("type=%s", f.Type)
		}
		ok, _ := newFrame(TypeAuthOK, f.ID, AuthOKPayload{MachineID: 12, ServerTime: time.Now().Unix()})
		raw, _ := json.Marshal(ok)
		_ = c.WriteMessage(websocket.TextMessage, raw)
	}))
	defer srv.Close()

	host := "http://" + strings.TrimPrefix(srv.URL, "http://")
	res := ProbeAuth(context.Background(), ClientConfig{
		APIHost:   host,
		MachineID: 12,
		Token:     "tok",
		Path:      "/",
	}, 2*time.Second)
	if !res.OK {
		t.Fatalf("%+v", res)
	}
}

func TestProbeAuthFail(t *testing.T) {
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		_, data, _ := c.ReadMessage()
		var f Frame
		_ = json.Unmarshal(data, &f)
		fail, _ := newFrame(TypeAuthFail, f.ID, AuthFailPayload{Error: "UNAUTHORIZED", Message: "bad"})
		raw, _ := json.Marshal(fail)
		_ = c.WriteMessage(websocket.TextMessage, raw)
	}))
	defer srv.Close()

	res := ProbeAuth(context.Background(), ClientConfig{
		APIHost:   srv.URL,
		MachineID: 1,
		Token:     "x",
		Path:      "/",
	}, 2*time.Second)
	if res.OK {
		t.Fatal("expected fail")
	}
	if !strings.Contains(res.Reason, "auth_fail") {
		t.Fatal(res.Reason)
	}
}
