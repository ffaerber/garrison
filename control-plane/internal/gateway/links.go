package gateway

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/stack"
)

// endLinks ends the share links (docs/sharing.md) whose maker is not in the
// unit any more, nor a root admin, and those of an app that is gone or not
// behind the sign-in any more: one made later under its name is another.
// What cannot be read ends nothing.
func (m *Members) endLinks(ctx context.Context, roots []string) error {
	if m.Links == nil {
		return nil
	}
	open, err := m.Links.OpenLinks(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, l := range open {
		why, err := m.linkOver(ctx, l, roots)
		if err == nil && why != "" {
			if err = m.Links.EndLink(ctx, l.ID); err == nil {
				log.Printf("members: ended %s's link to %s/%s: %s", l.By, l.Unit, l.App, why)
				if m.Events != nil {
					m.Events.Record(ctx, events.Event{Source: events.SourceGateway, Kind: events.KindPeople, Status: events.StatusOK,
						Unit: l.Unit, Audience: events.AudienceMembers, Actor: l.By,
						Title: fmt.Sprintf("%s's link to %s/%s ended: %s", l.By, l.Unit, l.App, why)})
				}
			}
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// linkOver says why l must end; "" if it need not.
func (m *Members) linkOver(ctx context.Context, l events.AppLink, roots []string) (string, error) {
	f := configFiles{g: m.Git, ns: l.Unit, ref: "main"}
	data, err := f.Read(ctx, stack.Dir+"/"+l.App+".yaml")
	if errors.Is(err, agents.ErrNotExist) {
		return "the app is gone", nil
	} else if err != nil {
		return "", err
	}
	if s, err := stack.ParseIn([]byte(data), l.Unit, l.App); err == nil && s.Environments[stack.MainEnvironment].Private == stack.ForNobody {
		return "the app is not behind the sign-in any more", nil
	}
	if slices.Contains(roots, l.By) {
		return "", nil
	}
	raw, err := f.Read(ctx, MembersFile)
	if err != nil {
		return "", err
	}
	if r, err := ParseRoster([]byte(raw)); err == nil && r.Role(l.By) == "" {
		return l.By + " is not in " + l.Unit + " any more", nil
	}
	return "", nil
}
