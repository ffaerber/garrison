package events

import (
	"os"
	"slices"
	"testing"
	"time"
)

// Devices, the key and what was told, in a real Postgres (as TestPostgres).
func TestPushesInPostgres(t *testing.T) {
	url := os.Getenv("GARRISON_TEST_POSTGRES")
	if url == "" {
		t.Skip("GARRISON_TEST_POSTGRES is not set")
	}
	pg, err := Open(ctx, url, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pg.Pool.Exec(ctx, "TRUNCATE push_key, push_devices, push_told"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []Pushes{pg, &MemoryPushes{}} {
		if k, err := p.PushKey(ctx, "first"); err != nil || k != "first" {
			t.Errorf("the key: %q %v", k, err)
		}
		if k, _ := p.PushKey(ctx, "second"); k != "first" {
			t.Errorf("the key kept: %q", k)
		}
		d := PushDevice{ID: "d1", Person: "alice", Name: "Phone", Kinds: []string{"done", "waits"}, Endpoint: "https://x/1", P256dh: "p", Auth: "a"}
		p.KeepPushDevice(ctx, d)
		d.Person, d.Kinds = "bob", []string{"alerts"}
		if err := p.KeepPushDevice(ctx, d); err != nil {
			t.Fatal(err)
		}
		ds, err := p.PushDevices(ctx)
		if err != nil || len(ds) != 1 || ds[0].Person != "bob" || !slices.Equal(ds[0].Kinds, d.Kinds) || ds[0].Endpoint != d.Endpoint || ds[0].At.IsZero() {
			t.Errorf("devices: %+v %v", ds, err)
		}
		p.DropPushDevice(ctx, "d1", "alice")
		if ds, _ := p.PushDevices(ctx); len(ds) != 1 {
			t.Error("alice dropped bob's device")
		}
		p.DropPushDevice(ctx, "d1", "bob")
		if ds, _ := p.PushDevices(ctx); len(ds) != 0 {
			t.Errorf("still there: %+v", ds)
		}
		p.TellOnce(ctx, "alice", []string{"a", "b"})
		if got, err := p.TellOnce(ctx, "alice", []string{"b", "c"}); err != nil || !slices.Equal(got, []string{"c"}) {
			t.Errorf("new to alice: %v %v", got, err)
		}
		if got, _ := p.TellOnce(ctx, "bob", []string{"a"}); !slices.Equal(got, []string{"a"}) {
			t.Errorf("new to bob: %v", got)
		}
		if got, err := p.TellOnce(ctx, "bob", nil); err != nil || len(got) != 0 {
			t.Errorf("nothing: %v %v", got, err)
		}
	}
	if err := pg.PrunePushes(ctx); err != nil {
		t.Error(err)
	}
}
