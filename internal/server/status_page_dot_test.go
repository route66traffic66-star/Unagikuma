package server

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
)

// A status page whose name has a dot opens: it was taken for a file and
// answered 404, while its data, feed and badge worked.
func TestStatusPageNameWithDot(t *testing.T) {
	e := newEnv(t, testBind+"shop.eu IN STATUSPAGE \"Shop Europe\" select=\"group:public\"\n",
		fstest.MapFS{"status.html": {Data: []byte("<html><head><title>x</title></head><body class=\"public\"><div id=\"app\"><div class=\"boot\"></div></div></body></html>")}, "app.css": {Data: []byte("a{}")}})
	e.setup()
	for path, want := range map[string]int{"/status/shop.eu": 200, "/status/shop.eu/": 200, "/status/shop.us": 404, "/status/app.css": 404} {
		resp, err := http.Get(e.ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != want || want == 200 && !strings.Contains(string(b), "Shop Europe") {
			t.Errorf("%s: %d, want %d", path, resp.StatusCode, want)
		}
	}
}
