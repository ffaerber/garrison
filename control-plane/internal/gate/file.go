package gate

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
)

// A link to one file of the library (docs/sharing.md, "One file"). The door
// checked the link and names its file in FileHeader; the gate shows that
// file, past the file browser, which knows nothing of the visitor:
// FilePath<token> is a page with it, FilePath<token>/<name> the file itself.
const (
	FilePath   = "/.garrison/file/"
	FileHeader = "X-Garrison-File"
)

// kinds are the files a browser may show by itself, as no script can be in
// them; every other is downloaded.
var kinds = map[string]string{
	".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png", ".gif": "image/gif", ".webp": "image/webp", ".avif": "image/avif",
	".mp4": "video/mp4", ".m4v": "video/mp4", ".webm": "video/webm", ".mov": "video/quicktime",
	".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".ogg": "audio/ogg", ".wav": "audio/wav", ".flac": "audio/flac",
	".pdf": "application/pdf", ".txt": "text/plain; charset=utf-8",
}

// largestPhoto is the largest JPEG whose inside is rewritten, in memory.
const largestPhoto = 64 << 20

func (g *Gate) file(w http.ResponseWriter, r *http.Request) {
	name, err := url.PathUnescape(r.Header.Get(FileHeader))
	if err != nil || name == "" || g.Files == "" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "a link only shows its file", http.StatusMethodNotAllowed)
		return
	}
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex")
	// Asked again each time: a link taken back shows nothing from a cache.
	h.Set("Cache-Control", "private, no-cache")
	f, info, err := g.open(name)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Printf("gate: a linked file: %v", err)
		}
		say(w, http.StatusNotFound, "This file is not there any more", "It was moved or deleted. Ask whoever sent you the link.")
		return
	}
	defer f.Close()
	base := path.Base(name)
	kind := kinds[strings.ToLower(path.Ext(base))]
	token, rest, whole := strings.Cut(strings.TrimPrefix(r.URL.Path, FilePath), "/")
	if !whole || rest == "" {
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self'; media-src 'self'; form-action 'none'; frame-ancestors 'none'")
		io.WriteString(w, filePage(r.Host, FilePath+url.PathEscape(token)+"/"+url.PathEscape(base), base, kind, info.Size()))
		return
	}
	if kind == "" {
		kind = "application/octet-stream"
	}
	h.Set("Content-Type", kind)
	how := "inline"
	if kind == "application/octet-stream" || r.URL.Query().Has("download") {
		how = "attachment"
	}
	h.Set("Content-Disposition", how+"; filename*=UTF-8''"+url.PathEscape(base))
	var body io.ReadSeeker = f
	if kind == "image/jpeg" {
		if info.Size() > largestPhoto {
			say(w, http.StatusRequestEntityTooLarge, "This picture is too large to show", "Ask whoever sent you the link for a smaller one.")
			return
		}
		raw, err := io.ReadAll(f)
		if err == nil {
			raw, err = withoutPlace(raw)
		}
		if err != nil {
			say(w, http.StatusUnprocessableEntity, "This picture cannot be shown", "Its file is damaged.")
			return
		}
		body = bytes.NewReader(raw)
	}
	http.ServeContent(w, r, "", info.ModTime(), body)
}

// open opens a file of the library: a plain one, and none a link in the
// folder leads to outside.
func (g *Gate) open(name string) (*os.File, os.FileInfo, error) {
	root, err := os.OpenRoot(g.Files)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	// Looked at first: opening a pipe would wait for its other end.
	info, err := root.Stat(name)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fs.ErrNotExist
	}
	f, err := root.Open(name)
	return f, info, err
}

const pageHead = `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>%[1]s</title>
<style>body{font:17px/1.5 system-ui,sans-serif;margin:0;padding:1rem;color:#222;background:#fafafa;display:flex;flex-direction:column;align-items:center;gap:1rem;min-height:calc(100vh - 2rem);justify-content:center;box-sizing:border-box}
img,video{max-width:100%%;max-height:80vh;border-radius:6px}audio{width:min(100%%,32rem)}h1{font-size:1.15rem;margin:0;overflow-wrap:anywhere}p{margin:0}a{color:#0a6a8c}
@media(prefers-color-scheme:dark){body{color:#eee;background:#151515}a{color:#8cdcf5}}</style>`

// filePage shows the file at src, as far as a browser can, with a way to
// keep it. A messenger reads the picture and the name from its head.
func filePage(host, src, name, kind string, size int64) string {
	n, s := html.EscapeString(name), html.EscapeString(src)
	head := fmt.Sprintf(`<meta property="og:title" content="%s"><meta property="og:type" content="website">`, n)
	show := ""
	switch {
	case strings.HasPrefix(kind, "image/"):
		head += fmt.Sprintf(`<meta property="og:image" content="https://%s%s">`, html.EscapeString(host), s)
		show = fmt.Sprintf(`<img src="%s" alt="%s">`, s, n)
	case strings.HasPrefix(kind, "video/"):
		show = fmt.Sprintf(`<video src="%s" controls playsinline preload="metadata"></video>`, s)
	case strings.HasPrefix(kind, "audio/"):
		show = fmt.Sprintf(`<audio src="%s" controls preload="metadata"></audio>`, s)
	case kind != "":
		show = fmt.Sprintf(`<p><a href="%s">Open it</a></p>`, s)
	}
	return fmt.Sprintf(pageHead, n) + head + "</head><body>" + show + "<h1>" + n + "</h1>" +
		fmt.Sprintf(`<p><a href="%s?download" download>Download</a> (%s)</p></body></html>`, s, sizeOf(size))
}

func say(w http.ResponseWriter, status int, title, more string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Del("Content-Disposition")
	w.WriteHeader(status)
	fmt.Fprintf(w, pageHead+"</head><body><h1>%[1]s</h1><p>%[2]s</p></body></html>", html.EscapeString(title), html.EscapeString(more))
}

// sizeOf is a size for people.
func sizeOf(n int64) string {
	for _, u := range []struct {
		of   int64
		name string
	}{{1 << 30, "GB"}, {1 << 20, "MB"}, {1 << 10, "KB"}} {
		if n >= u.of {
			return fmt.Sprintf("%.1f %s", float64(n)/float64(u.of), u.name)
		}
	}
	return fmt.Sprintf("%d bytes", n)
}

var errJPEG = errors.New("no whole JPEG")

// withoutPlace is a JPEG without what a camera wrote into it beside the
// picture: where and when it was taken, by which phone, a small copy of it,
// and what some phones append behind it (another picture, a short film). Only
// how it is turned stays. The picture itself is not changed.
func withoutPlace(b []byte) ([]byte, error) {
	if len(b) < 4 || b[0] != 0xff || b[1] != 0xd8 {
		return nil, errJPEG
	}
	out := []byte{0xff, 0xd8}
	turned := false
	for i := 2; ; {
		// Any number of ff may stand before a marker.
		for i+1 < len(b) && b[i] == 0xff && b[i+1] == 0xff {
			i++
		}
		if i+1 >= len(b) || b[i] != 0xff {
			return nil, errJPEG
		}
		m := b[i+1]
		if m == 0xd9 {
			return append(out, 0xff, 0xd9), nil
		}
		if i+4 > len(b) {
			return nil, errJPEG
		}
		n := int(binary.BigEndian.Uint16(b[i+2:]))
		if n < 2 || i+2+n > len(b) {
			return nil, errJPEG
		}
		seg, body := b[i:i+2+n], b[i+4:i+2+n]
		i += 2 + n
		switch {
		case m == 0xe1: // Exif, or XMP
			if o := orientation(body); o > 1 && !turned {
				turned = true
				out = append(out, 0xff, 0xe1, 0, 34, 'E', 'x', 'i', 'f', 0, 0, 'M', 'M', 0, 42, 0, 0, 0, 8, 0, 1, 0x01, 0x12, 0, 3, 0, 0, 0, 1, 0, byte(o), 0, 0, 0, 0, 0, 0)
			}
			continue
		case m == 0xe2 && !bytes.HasPrefix(body, []byte("ICC_PROFILE\x00")), // pictures appended; the colours stay
			m >= 0xe3 && m <= 0xef && m != 0xee, // the makers' own; ee says how the colours are kept
			m == 0xfe:                           // a comment
			continue
		}
		out = append(out, seg...)
		if m != 0xda {
			continue
		}
		// The picture's data, up to the next marker.
		from := i
		for ; i+1 < len(b); i++ {
			if b[i] == 0xff && b[i+1] != 0 && b[i+1] != 0xff && (b[i+1] < 0xd0 || b[i+1] > 0xd7) {
				break
			}
		}
		out = append(out, b[from:i]...)
	}
}

// orientation is how a photo is turned (1 to 8), from its Exif; 0 if it does
// not say.
func orientation(b []byte) int {
	t, ok := bytes.CutPrefix(b, []byte("Exif\x00\x00"))
	if !ok || len(t) < 8 {
		return 0
	}
	var e binary.ByteOrder = binary.BigEndian
	if t[0] == 'I' {
		e = binary.LittleEndian
	}
	at := int64(e.Uint32(t[4:]))
	if at+2 > int64(len(t)) {
		return 0
	}
	n := int64(e.Uint16(t[at:]))
	for i := int64(0); i < n; i++ {
		x := at + 2 + 12*i
		if x+12 > int64(len(t)) {
			return 0
		}
		if e.Uint16(t[x:]) == 0x0112 {
			if o := int(e.Uint16(t[x+8:])); o >= 1 && o <= 8 {
				return o
			}
			return 0
		}
	}
	return 0
}
