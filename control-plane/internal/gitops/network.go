package gitops

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"garrison/control-plane/internal/apply"
	"garrison/control-plane/internal/render"
	"garrison/control-plane/internal/stack"
)

// homeDevices are the apps that may reach devices of the home, as
// network/home.yaml of garrison's config says; the last that could be read,
// when the one there now cannot.
func (c *Config) homeDevices() *stack.Home {
	data, err := os.ReadFile(filepath.Join(c.WorkDir, "repos", "config", filepath.FromSlash(stack.HomeFile)))
	if errors.Is(err, os.ErrNotExist) {
		c.homeNet, c.homeErr = nil, ""
		return nil
	}
	var h *stack.Home
	if err == nil {
		h, err = stack.ParseHome(data)
	}
	if err != nil {
		if c.homeErr != err.Error() {
			log.Printf("network: %s/config/%s: %v", c.Org, stack.HomeFile, err)
			c.homeErr = err.Error()
		}
		return c.homeNet
	}
	c.homeNet, c.homeErr = h, ""
	return h
}

// outgoing keeps the rules on what apps and builds may reach in step with
// the machines' addresses and network/home.yaml, without a new deploy of the
// apps. A deploy sets its app's own (render.Kubernetes); this is for the
// apps that run already, also from before there were such rules.
func (c *Config) outgoing(ctx context.Context, apps map[string]App) {
	n, err := apply.Network(ctx, c.Run)
	if err != nil {
		log.Printf("network: %v", err)
		return
	}
	if !n.Main.IsValid() {
		return // without Traefik's address the rules would cut everybody off
	}
	home := c.homeDevices()
	var objs []map[string]any
	objs = append(objs, render.BuildsOutgoing(buildsNamespace, n)...)
	for _, key := range slices.Sorted(maps.Keys(apps)) {
		a := apps[key]
		var devices []stack.Device
		if a.Environment == stack.MainEnvironment {
			devices = home.Of(a.Unit, a.Repo)
		}
		labels := map[string]string{render.LabelUnit: a.Unit, render.LabelApp: a.Repo, render.LabelEnvironment: a.Environment, render.LabelStack: a.Stack}
		objs = append(objs, render.Outgoing(render.NamespaceOf(a.Stack), labels, n, devices))
	}
	var docs bytes.Buffer
	for _, o := range objs {
		b, err := json.Marshal(o)
		if err != nil {
			log.Printf("network: %v", err)
			return
		}
		fmt.Fprintf(&docs, "---\n%s\n", b)
	}
	sum := sha256.Sum256(docs.Bytes())
	set := hex.EncodeToString(sum[:])
	if set == c.outgoingSet {
		return
	}
	if _, err := c.Run(ctx, nil, docs.Bytes(), "kubectl", "apply", "--filename", "-"); err != nil {
		log.Printf("network: the rules on outgoing traffic: %v", err)
		return // tried again at the next sync
	}
	c.outgoingSet = set
	log.Printf("network: the rules on outgoing traffic of %d environments are set", len(apps))
}
