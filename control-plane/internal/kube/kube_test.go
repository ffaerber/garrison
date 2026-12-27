package kube

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

// The proxy passes a request on to its path at the API server with the
// service account's token, read anew each time, and without the browser's
// sign-in: its cookies, Authorization and the sign-in's X- headers.
func TestProxyAsTheServiceAccount(t *testing.T) {
	var got *http.Request
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		w.Write([]byte("ok"))
	}))
	defer api.Close()
	token := filepath.Join(t.TempDir(), "token")
	os.WriteFile(token, []byte("tok-1\n"), 0o600)
	u, _ := url.Parse(api.URL)
	c := &Client{URL: u, TokenFile: token, Transport: http.DefaultTransport}
	h := c.Screen("app-lab-desk", "desk")
	r := httptest.NewRequest("GET", "https://api.garrison.home.test/v1/apps/lab/desk.lab/vms/desk/screen", nil)
	r.Header.Set("Cookie", "session=browser")
	r.Header.Set("Authorization", "Basic browser")
	r.Header.Set("X-Forwarded-User", "erin")
	r.Header.Set("Sec-WebSocket-Protocol", "plain.kubevirt.io")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if got == nil {
		t.Fatalf("not passed on: %d %s", w.Code, w.Body)
	}
	if got.URL.Path != "/apis/subresources.kubevirt.io/v1/namespaces/app-lab-desk/virtualmachineinstances/desk/vnc" {
		t.Errorf("path %s", got.URL.Path)
	}
	if got.Header.Get("Authorization") != "Bearer tok-1" || got.Header.Get("Cookie") != "" || got.Header.Get("X-Forwarded-User") != "" {
		t.Errorf("headers %v", got.Header)
	}
	if got.Header.Get("Sec-WebSocket-Protocol") != "plain.kubevirt.io" {
		t.Errorf("the subprotocol did not go on: %v", got.Header)
	}
	os.WriteFile(token, []byte("tok-2"), 0o600)
	h.ServeHTTP(httptest.NewRecorder(), r)
	if got.Header.Get("Authorization") != "Bearer tok-2" {
		t.Errorf("the renewed token was not read: %v", got.Header.Get("Authorization"))
	}
}
