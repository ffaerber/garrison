package gitops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"

	"garrison/control-plane/internal/durable"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/storage"
)

// sparesFile, in WorkDir, names the unused disks the feed has told of.
const sparesFile = "spares.json"

// tellSpares tells root admins, in garrison's feed, of each disk nothing
// uses, once: a disk that is away for a while and back is not told again. It
// only tells: a pool is made of it when a root admin asks for one.
func (c *Config) tellSpares(ctx context.Context, spares []storage.Spare) {
	if c.WorkDir == "" || len(spares) == 0 {
		return
	}
	file, told := filepath.Join(c.WorkDir, sparesFile), map[string]bool{}
	data, err := os.ReadFile(file)
	if err == nil {
		err = json.Unmarshal(data, &told)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Printf("unused disks: %v", err) // told once more, rather than never
		told = map[string]bool{}
	}
	var fresh []storage.Spare
	for _, s := range spares {
		if s.ID == "" || told[s.Machine+"/"+s.ID] {
			continue
		}
		told[s.Machine+"/"+s.ID] = true
		fresh = append(fresh, s)
	}
	if len(fresh) == 0 {
		return
	}
	// Kept first: a disk told twice at every sync would fill the feed.
	if data, err = json.Marshal(told); err == nil {
		err = durable.Write(file, data, 0o644)
	}
	if err != nil {
		log.Printf("unused disks: %v", err)
		return
	}
	for _, s := range fresh {
		detail := "Nothing on it is touched. To use it, a root admin has a pool made of it from the Storage page."
		if s.Holds != "" {
			detail += " That erases what it holds."
		}
		c.record(ctx, events.Event{Kind: events.KindDisk, Status: events.StatusInfo, Unit: c.Org, Audience: events.AudienceMembers,
			Title: fmt.Sprintf("%s has an unused disk: %s", s.Machine, s.Text()), Detail: detail, Key: "disk:" + s.Machine + "/" + s.ID})
	}
}
