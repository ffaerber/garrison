package gate

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// photo is a JPEG as a phone makes it: turned, with a place and a maker in
// its Exif, a comment, and something appended.
func photo(t *testing.T) (plain, phone []byte) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 40, 30))
	for i := range 40 * 30 {
		img.Set(i%40, i/40, color.RGBA{uint8(i), uint8(i * 7), uint8(i * 13), 255})
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	plain = b.Bytes()
	exif := []byte("Exif\x00\x00II*\x00\x08\x00\x00\x00\x02\x00" + "\x0f\x01\x02\x00\x04\x00\x00\x00Cam\x00" + "\x12\x01\x03\x00\x01\x00\x00\x00\x06\x00\x00\x00" + "\x00\x00\x00\x00GPS 52.5N 13.4E")
	seg := func(m byte, body []byte) []byte {
		return append(binary.BigEndian.AppendUint16([]byte{0xff, m}, uint16(len(body)+2)), body...)
	}
	phone = append([]byte{0xff, 0xd8}, seg(0xe1, exif)...)
	phone = append(phone, seg(0xe1, []byte("http://ns.adobe.com/xap/1.0/\x00GPS"))...)
	phone = append(phone, seg(0xe2, []byte("MPF\x00GPS"))...)
	phone = append(phone, seg(0xe2, []byte("ICC_PROFILE\x00colours"))...)
	phone = append(phone, seg(0xfe, []byte("GPS"))...)
	phone = append(phone, plain[2:]...)
	return plain, append(phone, []byte("a film with GPS behind it")...)
}

func TestAPhotoGoesWithoutItsPlace(t *testing.T) {
	plain, phone := photo(t)
	got, err := withoutPlace(phone)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(got, []byte("GPS")) || bytes.Contains(got, []byte("Cam")) || !bytes.Contains(got, []byte("ICC_PROFILE")) {
		t.Errorf("what is left: %q", got[:200])
	}
	if o := orientation(got[6:]); o != 6 {
		t.Errorf("turned: %d", o)
	}
	a, err := jpeg.Decode(bytes.NewReader(got))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := jpeg.Decode(bytes.NewReader(plain))
	for i := range 40 * 30 {
		if a.At(i%40, i/40) != b.At(i%40, i/40) {
			t.Fatal("the picture changed")
		}
	}
	// Cut anywhere, it is refused or whole, and never a crash.
	for n := range phone {
		if out, err := withoutPlace(phone[:n]); err == nil && !bytes.Equal(out, got) {
			t.Fatalf("cut at %d: %d bytes", n, len(out))
		}
	}
}

func FuzzWithoutPlace(f *testing.F) {
	f.Add([]byte("\xff\xd8\xff\xe1\x00\x10Exif\x00\x00II*\x00\x08\x00\x00\x00\xff\xd9"))
	f.Fuzz(func(t *testing.T, b []byte) { withoutPlace(b); orientation(b) })
}

// A link shows its one file, and nothing a visitor asks for beside it.
func TestOneFile(t *testing.T) {
	_, phone := photo(t)
	dir := t.TempDir()
	lib := filepath.Join(dir, "lib")
	os.MkdirAll(filepath.Join(lib, "a b"), 0o755)
	write := func(p, s string) { os.WriteFile(p, []byte(s), 0o644) }
	write(filepath.Join(dir, "secret.txt"), "secret")
	write(filepath.Join(lib, "a b", `sweet "fruit" ü.mp4`), "0123456789")
	write(filepath.Join(lib, "p.JPG"), string(phone))
	write(filepath.Join(lib, "x.html"), "<script>")
	write(filepath.Join(lib, "x.svg"), "<svg onload=x>")
	os.Symlink(filepath.Join(dir, "secret.txt"), filepath.Join(lib, "out.txt"))
	passed := 0
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { passed++ }))
	defer app.Close()
	up, _ := url.Parse(app.URL)
	g := &Gate{Upstream: up, Key: "k", Header: "X-Garrison-Ingress", UserHeader: "X-Garrison-User", Files: lib}
	get := func(method, uri, file string, h ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "https://files.shop.home.test"+uri, nil)
		r.Header.Set("X-Garrison-Ingress", "k")
		if file != "" {
			r.Header.Set(FileHeader, url.PathEscape(file))
		}
		for i := 0; i+1 < len(h); i += 2 {
			r.Header.Set(h[i], h[i+1])
		}
		w := httptest.NewRecorder()
		g.ServeHTTP(w, r)
		return w
	}
	video := `a b/sweet "fruit" ü.mp4`
	w := get("GET", FilePath+"tok", video)
	if b := w.Body.String(); w.Code != 200 || !strings.Contains(b, "<video src=\""+FilePath+"tok/") || strings.Contains(b, `sweet "fruit"`) || strings.Contains(b, "a b/") {
		t.Errorf("the page: %d %s", w.Code, b)
	}
	if w := get("GET", FilePath+"tok/anything", video, "Range", "bytes=2-4"); w.Code != 206 || w.Body.String() != "234" || w.Header().Get("Content-Type") != "video/mp4" {
		t.Errorf("a part of the film: %d %q %v", w.Code, w.Body, w.Header())
	}
	if w := get("GET", FilePath+"tok/p", "p.JPG"); w.Code != 200 || w.Header().Get("Content-Type") != "image/jpeg" || bytes.Contains(w.Body.Bytes(), []byte("GPS")) {
		t.Errorf("the photo: %d %v", w.Code, w.Header())
	}
	if w := get("GET", FilePath+"tok", "p.JPG"); !strings.Contains(w.Body.String(), `og:image" content="https://files.shop.home.test/.garrison/file/tok/p.JPG"`) {
		t.Errorf("what a messenger reads: %s", w.Body)
	}
	for _, active := range []string{"x.html", "x.svg"} {
		if w := get("GET", FilePath+"tok/x", active); w.Header().Get("Content-Type") != "application/octet-stream" || !strings.HasPrefix(w.Header().Get("Content-Disposition"), "attachment") {
			t.Errorf("%s: %v", active, w.Header())
		}
	}
	for what, file := range map[string]string{"gone": "no.mp4", "a folder": "a b", "above the library": "../secret.txt", "a link out of it": "out.txt"} {
		if w := get("GET", FilePath+"tok/x", file); w.Code != 404 || strings.Contains(w.Body.String(), "secret") {
			t.Errorf("%s: %d %s", what, w.Code, w.Body)
		}
	}
	for what, w := range map[string]*httptest.ResponseRecorder{
		"no file named": get("GET", FilePath+"tok", ""),
		"written to":    get("PUT", FilePath+"tok", "p.JPG"),
		"another path":  get("GET", "/api/files", "p.JPG"),
	} {
		if w.Code < 400 && w.Header().Get("Content-Type") != "text/html; charset=utf-8" {
			t.Errorf("%s: %d", what, w.Code)
		}
	}
	// An address that leads out of it still shows the one file.
	if w := get("GET", FilePath+"tok/../../api/files", "p.JPG"); w.Header().Get("Content-Type") != "image/jpeg" {
		t.Errorf("out of its address: %d %v", w.Code, w.Header())
	}
	if passed != 0 {
		t.Errorf("the file browser was asked %d times", passed)
	}
	g.Files = ""
	if w := get("GET", FilePath+"tok", "p.JPG"); w.Code != 404 {
		t.Errorf("turned off: %d", w.Code)
	}
}
