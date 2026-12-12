package home

import (
	"context"
	"log"
	"net/http"
	"regexp"
	"strings"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/kube"
	"garrison/control-plane/internal/render"
)

// Screens are the apps' VMs (KubeVirt): their state for the apps list, and
// their screens, which the API passes on to the browser. kube.Client's.
type Screens interface {
	VMs(ctx context.Context) ([]kube.VM, error)
	Screen(ns, vm string) http.Handler
}

// MaySeeScreen says whether the person may use a unit's VMs' screens: a
// person of the unit, or a root admin, as for its snapshots. A screen is
// the machine's keyboard: someone who only reads the unit's config may not.
func MaySeeScreen(v events.Visibility, unit string) bool {
	return unit != agents.PlatformUnit && (v.All || v.Members[unit])
}

// withVMs adds the VMs of each environment to the apps, by namespace.
func (s *Server) withVMs(ctx context.Context, views []appView, v events.Visibility) {
	if s.Screens == nil {
		return
	}
	vms, err := s.Screens.VMs(ctx)
	if err != nil {
		log.Printf("home: VMs: %v", err)
		return
	}
	byNS := map[string][]kube.VM{}
	for _, vm := range vms {
		byNS[vm.Namespace] = append(byNS[vm.Namespace], vm)
	}
	for i := range views {
		if views[i].Unit == agents.PlatformUnit {
			continue
		}
		views[i].VMs = byNS[render.NamespaceOf(views[i].Stack)]
		views[i].Screen = len(views[i].VMs) > 0 && MaySeeScreen(v, views[i].Unit)
	}
}

var vmName = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)

// apiVMScreen passes the browser's WebSocket on to the VM's screen: for the
// unit's people, from Garrison's front end only (a page of another site
// would act for the person, as the browser sends their sign-in along).
func (s *Server) apiVMScreen(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	unit, stack, name := r.PathValue("unit"), r.PathValue("stack"), r.PathValue("vm")
	if !MaySeeScreen(v, unit) || !vmName.MatchString(name) {
		apiError(w, http.StatusNotFound, "no such VM")
		return
	}
	if o := r.Header.Get("Origin"); o != "https://app."+s.Domain {
		apiError(w, http.StatusForbidden, "only Garrison's own front end opens a VM's screen")
		return
	}
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		apiError(w, http.StatusBadRequest, "a VM's screen is a WebSocket (subprotocol plain.kubevirt.io)")
		return
	}
	apps, err := s.Apps.Apps(r.Context())
	if err != nil {
		apiError(w, http.StatusServiceUnavailable, "the apps cannot be read right now")
		return
	}
	for _, a := range apps {
		if a.Unit == unit && a.Stack == stack {
			log.Printf("home: %s opens the screen of %s in %s", v.Person, name, stack)
			s.Screens.Screen(render.NamespaceOf(a.Stack), name).ServeHTTP(w, r)
			return
		}
	}
	apiError(w, http.StatusNotFound, "no such VM")
}
