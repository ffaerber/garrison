package stack

import (
	"fmt"
	"slices"
)

// Who may open an address of an app, from narrow to wide.
const (
	openNobody   = iota // it has no address, or is not there
	openPeople          // Garrison's people, behind the sign-in (private)
	openSignup          // anyone who signs up (signin: public)
	openEveryone        // anyone who reaches the machine
)

func (s *Stack) openTo(env, service string) int {
	if s == nil {
		return openNobody
	}
	e, ok := s.Environments[env]
	if _, has := s.Services[service]; !ok || !has || s.ServiceHostname(env, service) == "" {
		return openNobody
	}
	switch {
	case e.Private:
		return openPeople
	case e.Signin == SigninPublic:
		return openSignup
	}
	return openEveryone
}

// Openings says what after opens to people without an account in Garrison
// that before does not, in plain words, one line per address and wider
// audience; none if it opens nothing. before is the stack as it is on main,
// nil for a new one.
func Openings(before, after *Stack) []string {
	if after == nil {
		return nil
	}
	var out []string
	for _, env := range after.EnvironmentNames() {
		for _, svc := range after.ServiceNames() {
			now := after.openTo(env, svc)
			if now <= openPeople || now <= before.openTo(env, svc) {
				continue
			}
			who := "everyone, without an account"
			if now == openSignup {
				who = "anyone who signs up"
			}
			out = append(out, fmt.Sprintf("opens %s to %s", after.ServiceHostname(env, svc), who))
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
