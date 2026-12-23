package gateway

import (
	"context"
	"fmt"
	"strings"

	"garrison/control-plane/internal/gitops"
)

// vulnerabilities answers list_vulnerabilities from the deployer's last scan
// (gitops.Scan). Where an app can be hurt is for its unit's people, and
// garrison's for root admins.
func (t *Tools) vulnerabilities(ctx context.Context, p Person, unit string) (string, error) {
	role, err := t.role(ctx, p, unit)
	if err != nil {
		return "", err
	}
	if role == "" {
		return "", refused{fmt.Sprintf("%s is not in %s, and only its people see where it is vulnerable", p.asker(), unit)}
	}
	s, err := gitops.ReadScan(t.WorkDir)
	if err != nil {
		return "", err
	}
	if s.At.IsZero() {
		return "The running images have not been scanned yet: it happens once a day, the first time about an hour after Garrison starts, unless SCAN_IMAGES=off in install.env.", nil
	}
	images := s.In(unit)
	if len(images) == 0 {
		return fmt.Sprintf("Nothing of %s ran at the last scan, %s.", unit, s.At.Format("2006-01-02 15:04 MST")), nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Known vulnerabilities of what %s ran at the last scan, %s:\n", unit, s.At.Format("2006-01-02 15:04 MST"))
	for _, i := range images {
		var where []string
		for _, w := range i.Where {
			if w.Unit == unit {
				where = append(where, w.Stack+"/"+w.Service)
			}
		}
		fmt.Fprintf(&b, "\n%s (%s)\n", i.Image, strings.Join(where, ", "))
		if i.Error != "" {
			fmt.Fprintf(&b, "  not scanned this time: %s\n", i.Error)
			if i.Counts == nil {
				continue
			}
		}
		fmt.Fprintf(&b, "  critical %d, high %d, medium %d, low %d; %d high or critical have a fix\n",
			i.Counts["Critical"], i.Counts["High"], i.Counts["Medium"], i.Counts["Low"]+i.Counts["Negligible"], i.Fixed)
		if i.Unsure > 0 {
			fmt.Fprintf(&b, "  %d more left out: the scanner compared them with another distribution's versions, so they say little either way\n", i.Unsure)
		}
		for _, f := range i.Urgent {
			fmt.Fprintf(&b, "  urgent: %s\n", f)
		}
	}
	return b.String(), nil
}
