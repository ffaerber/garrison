package hooks

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"garrison/control-plane/internal/gitserver"
)

func TestWake(t *testing.T) {
	w := &Wake{}
	a, b := w.Subscribe(), w.Subscribe()
	w.Poke()
	w.Poke() // two pokes count as one
	for _, c := range []<-chan struct{}{a, b} {
		select {
		case <-c:
		default:
			t.Fatal("not woken")
		}
		select {
		case <-c:
			t.Fatal("woken twice")
		default:
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if Sleep(ctx, time.Hour, nil) {
		t.Fatal("Sleep after the end")
	}
}

func TestFollow(t *testing.T) {
	dir := t.TempDir()
	st, err := gitserver.OpenStore(filepath.Join(dir, "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := &gitserver.Server{Store: st, Root: filepath.Join(dir, "repos"), ServiceKey: "k", URL: "https://git.garrison.example.com"}
	hs := httptest.NewServer(s.Handler())
	defer hs.Close()
	git := &gitserver.Client{URL: hs.URL, ServiceKey: "k"}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	wake := &Wake{}
	woken := wake.Subscribe()
	got := make(chan gitserver.Event, 10)
	go Follow(ctx, git, wake, 50*time.Millisecond, func(e gitserver.Event) { got <- e })
	time.Sleep(100 * time.Millisecond)
	git.PutUnit(ctx, "todo", gitserver.UnitIn{})
	git.PutRepo(ctx, "todo", "app", gitserver.RepoIn{})
	for {
		select {
		case e := <-got:
			if e.Kind == gitserver.EvRepoCreated {
				select {
				case <-woken:
				default:
					t.Fatal("an event did not wake the loops")
				}
				return
			}
		case <-ctx.Done():
			t.Fatal("no event")
		}
	}
}
