package systemx

import (
	"bytes"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"holdexar/server-go/internal/access"
)

func TestPosterDownloads(t *testing.T) {
	dir := t.TempDir()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 5, 5))); err != nil {
		t.Fatal(err)
	}
	const first = "Holdexar-20261218-093012.006-p01.png"
	const second = "Holdexar-20261218-093012.006-p02.png"
	save := func(want int, data []byte, names ...string) {
		t.Helper()
		var b bytes.Buffer
		mw := multipart.NewWriter(&b)
		for _, name := range names {
			part, err := mw.CreateFormFile(name, "blob")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := part.Write(data); err != nil {
				t.Fatal(err)
			}
		}
		if err := mw.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "/api/v1/export/poster/save", &b)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		w := httptest.NewRecorder()
		savePosterBatch(w, req, dir)
		if w.Code != want {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
	}
	save(400, buf.Bytes(), first, "../"+second)
	save(400, buf.Bytes()[:buf.Len()-1], first)
	save(400, []byte("not an image"), first)
	save(400, buf.Bytes())
	save(200, buf.Bytes(), first, second)
	save(409, buf.Bytes(), first)
	for _, name := range []string{first, second} {
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || !bytes.Equal(got, buf.Bytes()) {
			t.Fatal(name, err)
		}
	}
}

func TestPosterDownloadsRequireDirectLocalSession(t *testing.T) {
	gate, h, _ := dataTestEnv(t)
	access.SetLANEnabled(true)
	access.SetExtraHosts([]string{"192.168.1.5"})
	for _, path := range []string{"save", "open-folder"} {
		for _, test := range []struct {
			host, remote string
			proxy        bool
			want         int
		}{
			{"127.0.0.1", "127.0.0.1", false, 401},
			{"127.0.0.1", "127.0.0.1", true, 403},
			{"192.168.1.5", "192.168.1.42", false, 403},
		} {
			req := httptest.NewRequest(http.MethodPost, "http://"+test.host+":28765/api/v1/export/poster/"+path, nil)
			req.RemoteAddr = test.remote + ":31001"
			if test.want != 401 {
				session := httptest.NewRecorder()
				gate.Issue(session, req)
				req.AddCookie(session.Result().Cookies()[0])
			}
			if test.proxy {
				req.Header.Set("X-Forwarded-For", "192.168.1.42")
			}
			res := httptest.NewRecorder()
			h.ServeHTTP(res, req)
			if res.Code != test.want {
				t.Fatalf("%s %+v status=%d", path, test, res.Code)
			}
		}
	}
}
