package gitserver

import (
	"slices"
	"strings"
)

// LevelOf is what account may do in repo of unit u: a root admin and the
// unit's admins everything, its members write, others what the unit or
// the repo gives them by name; anyone signed in may read a public repo.
// An archived repo is read only.
func LevelOf(a *Account, u *Unit, r *Repo) Level {
	if a == nil {
		return None
	}
	l := None
	switch {
	case a.Root, hasName(u.Admins, a.Name):
		l = Admin
	case hasName(u.Members, a.Name):
		l = Write
	}
	for _, m := range []map[string]Level{u.Access, r.Access} {
		for name, v := range m {
			if strings.EqualFold(name, a.Name) && v > l {
				l = v
			}
		}
	}
	if (!r.Private || a.Reader || IsBuilder(a, u.Name)) && l < Read {
		l = Read
	}
	if r.Archived && l > Read {
		l = Read
	}
	return l
}

// UnitLevel is what account may do in a unit itself: admin for its admins
// and root admins, write for its members.
func UnitLevel(a *Account, u *Unit) Level {
	switch {
	case a == nil:
		return None
	case a.Root, hasName(u.Admins, a.Name):
		return Admin
	case hasName(u.Members, a.Name):
		return Write
	}
	if l, ok := nameIn(u.Access, a.Name); ok {
		return l
	}
	return None
}

// inRoles tells whether account a is one of who: roles of unit u
// ("admins", "members", "root") or account names.
func inRoles(a *Account, u *Unit, who []string) bool {
	for _, w := range who {
		switch w {
		case "admins":
			if a.Root || hasName(u.Admins, a.Name) {
				return true
			}
		case "members":
			if hasName(u.Members, a.Name) {
				return true
			}
		case "root":
			if a.Root {
				return true
			}
		default:
			if strings.EqualFold(w, a.Name) {
				return true
			}
		}
	}
	return false
}

func hasName(names []string, name string) bool {
	return slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, name) })
}

func nameIn(m map[string]Level, name string) (Level, bool) {
	for n, l := range m {
		if strings.EqualFold(n, name) {
			return l, true
		}
	}
	return None, false
}

// BuilderName is the build account of a unit, whose tokens its builds use.
func BuilderName(unit string) string { return unit + "-builder" }

// IsBuilder tells whether a is the build account of unit: it reads the
// unit's repos and pushes its images.
func IsBuilder(a *Account, unit string) bool {
	return a != nil && a.Kind == KindBuild && strings.EqualFold(a.Name, BuilderName(unit))
}
