package stack

import (
	"fmt"
	"slices"
)

// Who may open an address of an app, from narrow to wide.
const (
	openNobody   = iota // it has no address, or is not there
	openUnit            // the unit's people, behind the sign-in (private: unit)
	openPeople          // everyone with an account in Garrison (private: true)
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
	case e.Private == ForUnit:
		return openUnit
	case e.Private != ForNobody:
		return openPeople
	case e.Signin == SigninPublic:
		return openSignup
	}
	return openEveryone
}

// Openings says what after opens to people without an account in Garrison
// that before does not, and what was for the unit's people alone to everyone
// with one, in plain words, one line per address and wider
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
			was := before.openTo(env, svc)
			if now <= was || now <= openPeople && was != openUnit {
				continue
			}
			who := "everyone, without an account"
			switch now {
			case openPeople:
				who = "everyone with an account in Garrison, not only the unit's people"
			case openSignup:
				who = "anyone who signs up"
			}
			out = append(out, fmt.Sprintf("opens %s to %s", after.ServiceHostname(env, svc), who))
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
