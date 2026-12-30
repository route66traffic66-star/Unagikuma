package server

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// The preview says what the import will do: what cannot be written is left
// out in both, and the rest comes in.
func TestThePreviewOfAnImportIsWhatIsImported(t *testing.T) {
	e := newEnv(t, testBind, nil)
	e.setup()
	const backup = `{"version":"1.23.16","notificationList":[],"monitorList":[
	{"id":1,"name":"shop","type":"http","url":"https://shop.example.com/","interval":60,"retryInterval":60,"timeout":48,"active":true,"accepted_statuscodes":["200-299"]},
	{"id":2,"name":"slow","type":"http","url":"https://slow.example.com/","interval":1200,"retryInterval":60,"timeout":960,"active":true,"accepted_statuscodes":["200-299"]},
	{"id":3,"name":"files","type":"http","url":"ftp://files.example.com/","interval":60,"retryInterval":60,"timeout":48,"active":true,"accepted_statuscodes":["200-299"]}]}`
	post := func(q string) map[string]any {
		req, _ := http.NewRequest("POST", e.ts.URL+"/api/v1/import/kuma"+q, strings.NewReader(backup))
		req.Header.Set("X-Unagikuma-CSRF", e.csrf)
		resp, err := e.c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		var out map[string]any
		if err := json.Unmarshal(b, &out); err != nil || resp.StatusCode != 200 {
			t.Fatalf("%s: %d %s", q, resp.StatusCode, b)
		}
		return out
	}
	preview, done := post(""), post("?apply=1")
	for _, r := range []map[string]any{preview, done} {
		if r["monitors"].(float64) != 2 {
			t.Fatalf("%v monitors", r["monitors"])
		}
		for _, x := range r["items"].([]any) {
			it := x.(map[string]any)
			want := map[string]string{"shop": "imported", "slow": "attention", "files": "left-out"}[it["source"].(string)]
			if it["status"] != want {
				t.Errorf("%v is %v, want %s", it["source"], it["status"], want)
			}
		}
	}
	cfg := e.app.Config().Config
	if cfg.FindMonitor("shop") == nil || cfg.FindMonitor("slow") == nil || cfg.FindMonitor("files") != nil {
		t.Fatalf("imported:\n%s", e.app.Config().Text)
	}
}
