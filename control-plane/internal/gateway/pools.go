package gateway

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/stack"
	"garrison/control-plane/internal/storage"
)

// ProposePool proposes, as the root admin as, the pool asked for in
// garrison's storage/pools.yaml, of disks that rep, what the machines report,
// says nothing uses. The deployer makes it once the change is merged.
func (g *Git) ProposePool(ctx context.Context, as string, rep storage.Report, ask storage.PoolAsk) (int, error) {
	if admin, err := g.IsAdmin(ctx, as); err != nil {
		return 0, err
	} else if !admin {
		return 0, fmt.Errorf("%w: only root admins make pools", ErrForbidden)
	}
	raw, err := (configFiles{g: g, ns: PlatformUnit, ref: "main"}).Read(ctx, stack.PoolsFile)
	if err != nil && !errors.Is(err, agents.ErrNotExist) {
		return 0, err
	}
	have, err := stack.ParsePools([]byte(raw))
	if err != nil {
		return 0, fmt.Errorf("%w: %s cannot be read, so nothing was changed: %v", storage.ErrRefused, stack.PoolsFile, err)
	}
	p, err := rep.Plan(ask, have.Pools)
	if err != nil {
		return 0, err
	}
	text, err := stack.AddPool([]byte(raw), p)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", storage.ErrRefused, err)
	}
	var desc strings.Builder
	fmt.Fprintf(&desc, "Merged, the deployer makes the ZFS pool %s on %s, of:\n\n", p.Name, p.Machine)
	for _, s := range rep.Spares {
		for _, d := range p.Disks {
			if s.Machine == p.Machine && s.ID == d {
				fmt.Fprintf(&desc, "- %s\n", s.Text())
			}
		}
	}
	desc.WriteString("\n" + stack.LayoutMeans(p.Layout))
	if len(p.Erase) > 0 {
		fmt.Fprintf(&desc, "\n\n**What is on these disks now is erased for good:** %s", strings.Join(p.Erase, ", "))
	}
	c, err := g.ProposeAs(ctx, as, PlatformUnit, ConfigRepo, map[string]string{stack.PoolsFile: string(text)},
		fmt.Sprintf("Make the pool %s on %s", p.Name, p.Machine), desc.String(), "", "")
	return c.Number, err
}
