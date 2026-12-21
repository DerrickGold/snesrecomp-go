package workbench

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalOnly(t *testing.T) {
	s := server{projects: []Project{{Name: "test", ROM: "local-rom"}}}
	h := s.handler("127.0.0.1:8123")
	for _, v := range []struct {
		host, origin, header, path, body string
		code                             int
	}{
		{"localhost", "", "1", "/api/catalog", "", 403},
		{"127.0.0.1:8123", "https://example.org", "1", "/api/catalog", "", 403},
		{"127.0.0.1:8123", "", "", "/api/catalog", "", 403},
		{"127.0.0.1:8123", "", "1", "/api/catalog", "", 200},
		{"127.0.0.1:8123", "", "1", "/api/run", `{"Game":"test","Level":"O2","Flags":{"unknown":true}}`, 400},
		{"127.0.0.1:8123", "", "1", "/api/run", `{"Game":"test","Level":"O2","ROM":"file"}`, 400},
		{"127.0.0.1:8123", "", "1", "/api/run", `{"Game":"elsewhere","Level":"O2"}`, 400},
	} {
		method := "GET"
		if v.body != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, v.path, strings.NewReader(v.body))
		r.Host = v.host
		r.Header.Set("Origin", v.origin)
		r.Header.Set("X-Workbench", v.header)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != v.code || strings.Contains(w.Body.String(), "local-rom") {
			t.Fatalf("%+v got %d %s", v, w.Code, w.Body.String())
		}
	}
}
func TestIndex(t *testing.T) {
	a := `{"Name":"first","Before":[{"PC":55}],"Block":{"PC":55}}`
	b := `{"Name":"second","Before":[{"PC":89}],"After":[],"Block":{"PC":89}}`
	res := &result{dir: t.TempDir(), ID: 2}
	if err := os.WriteFile(filepath.Join(res.dir, "blocks.jsonl"), []byte(a+"\n"+b+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := res.index(); err != nil {
		t.Fatal(err)
	}
	if len(res.Blocks) != 2 || res.Blocks[0].Changed || !res.Blocks[1].Changed || res.Blocks[1].Block.PC != 89 || res.Blocks[0].PCs[0] != 55 {
		t.Fatal(res.Blocks)
	}
	s := server{last: res}
	for path, code := range map[string]int{"/api/block/2/1": 200, "/api/block/1/1": 404, "/api/block/2/2": 404, "/api/block/2/-1": 404} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("X-Workbench", "1")
		s.handler(r.Host).ServeHTTP(w, r)
		if w.Code != code || code == 200 && (!json.Valid(w.Body.Bytes()) || strings.TrimSpace(w.Body.String()) != b) {
			t.Fatal(path, w.Body.String())
		}
	}
}
