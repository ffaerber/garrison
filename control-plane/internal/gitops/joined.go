package gitops

import (
	"context"
	"fmt"
	"log"
	"strings"

	"garrison/control-plane/internal/apply"
	"garrison/control-plane/internal/events"
)

// poolRootTalos is where a machine of Talos mounts the pool (POOL_ROOT of
// installer/talos/host.sh).
const poolRootTalos = "/var/garrison"

// joinMachines gives each machine that joined on Talos its pool, once, and
// tells the feed: then apps and their data may go there. A refusal is told
// once, and tried again at every sync, as somebody may empty the disk.
func (c *Config) joinMachines(ctx context.Context) {
	if c.Host != apply.HostTalos {
		return
	}
	joining, err := apply.JoiningMachines(ctx, c.Run)
	if err != nil {
		log.Printf("machines: %v", err)
		return
	}
	for _, j := range joining {
		made, err := apply.JoinPool(ctx, c.Run, j, poolRootTalos)
		if err == nil {
			err = apply.MarkJoined(ctx, c.Run, j.Name)
		}
		ev := events.Event{Kind: events.KindMachine, Unit: c.Org, Key: "joined:" + j.Name}
		if err != nil {
			log.Printf("machines: the pool of %s: %v", j.Name, err)
			if c.joinErr == nil {
				c.joinErr = map[string]string{}
			}
			if c.joinErr[j.Name] == err.Error() {
				continue
			}
			c.joinErr[j.Name] = err.Error()
			ev.Status, ev.Key = events.StatusFailed, ev.Key+":failed"
			ev.Title = fmt.Sprintf("%s joined, but its pool could not be made: no data goes there yet", j.Name)
			ev.Detail = strings.TrimPrefix(strings.TrimPrefix(err.Error(), apply.ErrPoolRefused.Error()), "\n")
			c.record(ctx, ev)
			continue
		}
		if !made {
			continue // a machine renamed, whose pool was there
		}
		log.Printf("machines: %s joined", j.Name)
		ev.Status = events.StatusOK
		ev.Title = fmt.Sprintf("%s is a machine of this Garrison now", j.Name)
		ev.Detail = "Apps, their data and the agents' sandboxes may run there from now on. The Storage page lists its pool."
		c.record(ctx, ev)
	}
}
