package installpage

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// Registry serves the one image of an OCI layout, whatever name it is asked
// by: Talos's installer, which Talos pulls from this machine itself, so that
// what goes on the disk is what the image brought.
func Registry(layout string) http.Handler {
	blob := func(w http.ResponseWriter, r *http.Request, digest, kind string) {
		algo, hash, ok := strings.Cut(digest, ":")
		if !ok || algo != "sha256" || strings.Trim(hash, "0123456789abcdef") != "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", kind)
		w.Header().Set("Docker-Content-Digest", digest)
		http.ServeFile(w, r, filepath.Join(layout, "blobs", algo, hash))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Docker-Distribution-Api-Version", "registry/2.0")
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(parts) == 1 && parts[0] == "v2" {
			return
		}
		if len(parts) < 4 || parts[0] != "v2" {
			http.NotFound(w, r)
			return
		}
		what, ref := parts[len(parts)-2], parts[len(parts)-1]
		switch what {
		case "blobs":
			blob(w, r, ref, "application/octet-stream")
		case "manifests":
			var index struct {
				Manifests []struct {
					MediaType string `json:"mediaType"`
					Digest    string `json:"digest"`
				} `json:"manifests"`
			}
			b, err := os.ReadFile(filepath.Join(layout, "index.json"))
			if err != nil || json.Unmarshal(b, &index) != nil || len(index.Manifests) != 1 {
				http.Error(w, "no image", http.StatusInternalServerError)
				return
			}
			m := index.Manifests[0]
			if strings.HasPrefix(ref, "sha256:") && ref != m.Digest {
				http.NotFound(w, r)
				return
			}
			blob(w, r, m.Digest, m.MediaType)
		default:
			http.NotFound(w, r)
		}
	})
}
