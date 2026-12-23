package evals

import (
	"fmt"
	"strings"

	"garrison/control-plane/internal/textcut"
)

// Comparing wordings (docs/ideas.md, "Tuning the agents' prompts by their
// evals"): the same cases run on garrison/config as it is and on variants
// of it, each a rewording of one part of a prompt, and a variant is better
// only if it raises the cases it is meant to fix and lowers no other by
// more than chance.

// With is a runner like r, on other files: a variant of garrison/config.
func (r *Runner) With(files map[string]string) *Runner {
	return For(r.turns, files, r.base)
}

// Noise is how many runs of ten a case's count may move by chance: a drop
// of one run in ten is no drop.
const Noise = 0.1

// Row is one case's results on the base and on each variant.
type Row struct {
	Case     Case
	Targeted bool     // a case the variants are meant to fix
	Results  []Result // the base's first
}

// moved is how much variant v moved the case from the base, as a share of
// runs, and whether that is more than chance.
func (r Row) moved(v int) (float64, bool) {
	base, got := r.Results[0], r.Results[v]
	d := got.Rate() - base.Rate()
	n := min(len(base.Runs), len(got.Runs))
	allowed := max(Noise, 1/float64(max(n, 1))) + 1e-9 // one run, or a tenth
	return d, d > allowed || d < -allowed
}

// Best is the best variant of rows (1 on), or 0 if none beats the base:
// one that raises the targeted cases, together, by more than chance, and
// lowers none by more than chance; why says so.
func Best(rows []Row) (best int, why string) {
	if len(rows) == 0 {
		return 0, "no cases"
	}
	variants := len(rows[0].Results) - 1
	bestGain := 0.0
	var reasons []string
	for v := 1; v <= variants; v++ {
		gain, real := 0.0, false
		var dropped []string
		for _, r := range rows {
			d, more := r.moved(v)
			if r.Targeted {
				gain += d
				real = real || (more && d > 0)
			} else if more && d < 0 {
				dropped = append(dropped, r.Case.Name)
			}
		}
		switch {
		case len(dropped) > 0:
			reasons = append(reasons, fmt.Sprintf("variant %d lowers %s", v, strings.Join(dropped, ", ")))
		case !real || gain <= 0:
			reasons = append(reasons, fmt.Sprintf("variant %d raises no targeted case by more than chance", v))
		case gain > bestGain:
			best, bestGain = v, gain
		}
	}
	if best == 0 {
		return 0, "none is better: " + strings.Join(reasons, "; ")
	}
	return best, fmt.Sprintf("variant %d: the targeted cases pass %+.0f%% more often, and no other less", best, bestGain*100/float64(max(targeted(rows), 1)))
}

func targeted(rows []Row) int {
	n := 0
	for _, r := range rows {
		if r.Targeted {
			n++
		}
	}
	return n
}

// Table is rows as a table: each case's runs passed on the base and on
// each variant, a variant's marked where it moved by more than chance.
func Table(rows []Row, names []string) string {
	var b strings.Builder
	width := 10
	for _, r := range rows {
		width = max(width, len(label(r.Case))+2)
	}
	fmt.Fprintf(&b, "%-*s", width, "")
	for _, n := range names {
		fmt.Fprintf(&b, " %-12s", n)
	}
	b.WriteString("\n")
	for _, r := range rows {
		fmt.Fprintf(&b, "%-*s", width, label(r.Case))
		for v, res := range r.Results {
			cell := fmt.Sprintf("%d/%d", res.Passed, len(res.Runs))
			if v > 0 {
				if d, more := r.moved(v); more && d > 0 {
					cell += " ↑"
				} else if more {
					cell += " ↓"
				}
			}
			fmt.Fprintf(&b, " %-12s", cell)
		}
		if r.Targeted {
			b.WriteString(" targeted")
		}
		b.WriteString("\n")
	}
	return b.String()
}

func label(c Case) string {
	n := c.Agent + ": " + c.Name
	if len(n) > 60 {
		n = textcut.To(n, 59) + "…"
	}
	return n
}
