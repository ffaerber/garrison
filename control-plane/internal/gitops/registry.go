package gitops

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"garrison/control-plane/internal/gitserver"
)

// Copying an image in the installation's registry, from one unit's name
// to another's, for a transfer: images are named
// <registry>/<unit>/<repo>:<commit>, and the app's commits deployed now
// must exist under the new unit's name before it deploys there. Later
// commits the build makes there itself.

// manifestTypes are the manifests the registry is asked for.
var manifestTypes = []string{
	"application/vnd.oci.image.index.v1+json",
	"application/vnd.docker.distribution.manifest.list.v2+json",
	"application/vnd.oci.image.manifest.v1+json",
	"application/vnd.docker.distribution.manifest.v2+json",
}

// registry talks to the registry as the platform, with a token of the Git
// server's for the images named in scopes (repository:NAME:ACTIONS).
type registry struct {
	c      *Config
	scopes []string
	token  string
}

func (r *registry) do(ctx context.Context, method, path string, header http.Header, body io.Reader, size int64) (*http.Response, error) {
	u := path
	if !strings.HasPrefix(u, "http") {
		u = r.c.registryURL() + path
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	if size >= 0 {
		req.ContentLength = size
	}
	for k, v := range header {
		req.Header[k] = v
	}
	if r.token == "" {
		if err := r.sign(ctx); err != nil {
			return nil, err
		}
	}
	req.Header.Set("Authorization", "Bearer "+r.token)
	return r.c.HTTP.Do(req)
}

// sign gets a token for r's scopes from the Git server; it holds ten minutes.
func (r *registry) sign(ctx context.Context) error {
	q := url.Values{"service": {gitserver.RegistryService}, "scope": r.scopes}
	tr, err := http.NewRequestWithContext(ctx, http.MethodGet, r.c.gitURL()+"/registry/token?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	tr.Header.Set("Authorization", "Bearer "+r.c.password)
	resp, err := r.c.HTTP.Do(tr)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var t struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&t); err != nil || t.Token == "" {
		return fmt.Errorf("registry token: %s %v", resp.Status, err)
	}
	r.token = t.Token
	return nil
}

// has tells whether the registry holds name:tag.
func (r *registry) has(ctx context.Context, name, tag string) bool {
	if !slices.Contains(r.scopes, "repository:"+name+":pull") {
		r.scopes, r.token = append(r.scopes, "repository:"+name+":pull"), ""
	}
	resp, err := r.do(ctx, http.MethodHead, "/v2/"+name+"/manifests/"+tag, http.Header{"Accept": manifestTypes}, nil, -1)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// copyImage copies the image from:tag (e.g. research/news) to to:tag,
// with every manifest and blob it needs; nothing if to has it already.
func (c *Config) copyImage(ctx context.Context, from, to, tag string) error {
	r := &registry{c: c, scopes: []string{"repository:" + from + ":pull", "repository:" + to + ":pull,push"}}
	if resp, err := r.do(ctx, http.MethodHead, "/v2/"+to+"/manifests/"+tag, http.Header{"Accept": manifestTypes}, nil, -1); err == nil {
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return nil
		}
	}
	return r.copyManifest(ctx, from, to, tag)
}

// copyManifest copies the manifest ref (a tag or a digest) of from to to,
// after what it names: an index's manifests, an image's config and layers.
func (r *registry) copyManifest(ctx context.Context, from, to, ref string) error {
	resp, err := r.do(ctx, http.MethodGet, "/v2/"+from+"/manifests/"+ref, http.Header{"Accept": manifestTypes}, nil, -1)
	if err != nil {
		return err
	}
	data, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s:%s: %s", from, ref, resp.Status)
	}
	kind := resp.Header.Get("Content-Type")
	var m struct {
		Manifests []struct {
			Digest string `json:"digest"`
		} `json:"manifests"`
		Config struct {
			Digest string `json:"digest"`
		} `json:"config"`
		Layers []struct {
			Digest string `json:"digest"`
		} `json:"layers"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return fmt.Errorf("%s:%s: %w", from, ref, err)
	}
	for _, sub := range m.Manifests {
		if err := r.copyManifest(ctx, from, to, sub.Digest); err != nil {
			return err
		}
	}
	blobs := []string{}
	if m.Config.Digest != "" {
		blobs = append(blobs, m.Config.Digest)
	}
	for _, l := range m.Layers {
		blobs = append(blobs, l.Digest)
	}
	for _, d := range blobs {
		if err := r.copyBlob(ctx, from, to, d); err != nil {
			return err
		}
	}
	put, err := r.do(ctx, http.MethodPut, "/v2/"+to+"/manifests/"+ref, http.Header{"Content-Type": {kind}}, bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	put.Body.Close()
	if put.StatusCode/100 != 2 {
		return fmt.Errorf("%s:%s: %s", to, ref, put.Status)
	}
	return nil
}

// copyBlob copies a blob of from to to, unless to has it.
func (r *registry) copyBlob(ctx context.Context, from, to, digest string) error {
	if resp, err := r.do(ctx, http.MethodHead, "/v2/"+to+"/blobs/"+digest, nil, nil, -1); err == nil {
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return nil
		}
	}
	// Mounted from the other repo where the registry can; else sent.
	start, err := r.do(ctx, http.MethodPost, "/v2/"+to+"/blobs/uploads/?mount="+url.QueryEscape(digest)+"&from="+url.QueryEscape(from), nil, nil, 0)
	if err != nil {
		return err
	}
	start.Body.Close()
	if start.StatusCode == http.StatusCreated {
		return nil
	}
	if start.StatusCode != http.StatusAccepted {
		return fmt.Errorf("upload to %s: %s", to, start.Status)
	}
	loc, err := start.Request.URL.Parse(start.Header.Get("Location"))
	if err != nil {
		return err
	}
	src, err := r.do(ctx, http.MethodGet, "/v2/"+from+"/blobs/"+digest, nil, nil, -1)
	if err != nil {
		return err
	}
	defer src.Body.Close()
	if src.StatusCode != http.StatusOK {
		return fmt.Errorf("%s@%s: %s", from, digest, src.Status)
	}
	q := loc.Query()
	q.Set("digest", digest)
	loc.RawQuery = q.Encode()
	put, err := r.do(ctx, http.MethodPut, loc.String(), http.Header{"Content-Type": {"application/octet-stream"}}, src.Body, src.ContentLength)
	if err != nil {
		return err
	}
	put.Body.Close()
	if put.StatusCode/100 != 2 {
		return fmt.Errorf("%s@%s: %s", to, digest, put.Status)
	}
	return nil
}
