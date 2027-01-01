package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"garrison/control-plane/internal/agentapi"
	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/evals"
	"garrison/control-plane/internal/sandbox"
)

// evalCmd runs the agents' evals (internal/evals): each case several
// times, on the real LLM, in sandboxes on this machine's Docker, with a
// fake for every tool. It fails if a case passed less often than -min.
func evalCmd(args []string) error {
	fl := flag.NewFlagSet("eval", flag.ExitOnError)
	agent := fl.String("agent", "", "only this agent's cases (commander, todo/coder)")
	only := fl.String("case", "", "only the cases whose name matches this regular expression")
	runs := fl.Int("runs", 5, "runs of each case that sets none")
	min := fl.Float64("min", 0.8, "the share of runs a case must pass")
	files := fl.String("files", "", "garrison/config's files from this folder (e.g. a checkout's templates/garrison-config); default: the ones built in")
	llmURL := fl.String("llm", os.Getenv("EVAL_LLM"), "the LLM's OpenAI-compatible API, e.g. http://localhost:11434/v1")
	keyFile := fl.String("llm-key-file", "", "a file holding the LLM's API key; else $EVAL_LLM_KEY")
	model := fl.String("model", os.Getenv("EVAL_MODEL"), "the model every agent runs on")
	socket := fl.String("docker", "/var/run/docker.sock", "the Docker daemon's socket, where the sandboxes run")
	image := fl.String("image", "garrison-sandbox:eval", "the sandbox image (docker build -t garrison-sandbox:eval sandbox)")
	network := fl.String("network", "garrison-evals", "the sandboxes' Docker network, an internal one that this process is on too")
	out := fl.String("out", "", "write each case's runs, with their calls and answers, as JSON into this folder")
	var sampling agents.Sampling
	fl.Func("temperature", "over every agent's own sampling (agent.yaml): the temperature, 0 to 2", floatFlag(&sampling.Temperature))
	fl.Func("top-p", "over every agent's own: top_p", floatFlag(&sampling.TopP))
	fl.Func("min-p", "over every agent's own: min_p", floatFlag(&sampling.MinP))
	fl.Func("top-k", "over every agent's own: top_k", func(v string) error {
		var k int
		_, err := fmt.Sscanf(v, "%d", &k)
		sampling.TopK = &k
		return err
	})
	fl.Func("seed", "every run's seed; default: run i has seed i, so runs differ but repeat", func(v string) error {
		var n int64
		_, err := fmt.Sscanf(v, "%d", &n)
		sampling.Seed = &n
		return err
	})
	record := fl.String("record", "", "recorded turns (bin/traces/STEP.jsonl): list them, or with -turn make a case of one")
	turn := fl.Int64("turn", 0, "with -record: the turn to make a case of")
	compare := fl.String("compare", "", "variants of garrison/config to compare with -files (or the built-in ones), folders separated by commas: the same cases on each, a table, and the best variant, if one is better by more than chance")
	target := fl.String("target", "", "with -compare: the cases the variants are meant to fix (a regular expression of their names); default: all")
	replay := fl.String("replay", "", "recorded turns (bin/traces/STEP.jsonl): with -turn, what the agent service's harness makes of that turn's events now, with no LLM")
	save := fl.String("save", "", "with -replay and -turn: write the turn as a replay test (control-plane/internal/agentapi/testdata/replay/NAME.json), expecting what it makes of it now")
	answers := fl.String("answers", "", "recorded turns (a .jsonl file, or a folder of them, as bin/traces): say which of the cases' tool answers the real ones no longer match, without running any")
	talks := fl.Bool("talks", false, "hold the agents' conversations (agents/<name>/talks.yaml) instead of their cases: a model, the same one, plays the person")
	fl.Parse(args)
	if *record != "" {
		return recordCmd(*record, *turn)
	}
	if *replay != "" {
		return replayCmd(*replay, *turn, *save)
	}
	all := agents.PlatformFiles()
	if *files != "" {
		var err error
		if all, err = readTree(*files); err != nil {
			return err
		}
	}
	cases, err := evals.Cases(all, *agent)
	if err != nil {
		return err
	}
	held, err := evals.Talks(all, *agent)
	if err != nil {
		return err
	}
	if *only != "" {
		re, err := regexp.Compile(*only)
		if err != nil {
			return err
		}
		held = slices.DeleteFunc(held, func(t evals.Talk) bool { return !re.MatchString(t.Name) })
		kept := cases[:0]
		for _, c := range cases {
			if re.MatchString(c.Name) {
				kept = append(kept, c)
			}
		}
		cases = kept
	}
	if (*talks && len(held) == 0) || (!*talks && len(cases) == 0) {
		return fmt.Errorf("eval: no cases")
	}
	if *answers != "" {
		return answersCmd(cases, *answers)
	}
	if *llmURL == "" || *model == "" {
		return fmt.Errorf("eval: -llm and -model (or EVAL_LLM, EVAL_MODEL) are required")
	}
	if why := sampling.Check(); len(why) > 0 {
		return fmt.Errorf("eval: %s", strings.Join(why, "; "))
	}
	// The agent service's log (sandboxes started, turns ended) goes into a
	// file beside the results, else nowhere: the output is the table.
	log.SetOutput(io.Discard)
	if *out != "" {
		if err := os.MkdirAll(*out, 0o755); err != nil {
			return err
		}
		f, err := os.Create(filepath.Join(*out, "eval.log"))
		if err != nil {
			return err
		}
		defer f.Close()
		log.SetOutput(f)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	llm := &agentapi.LLM{URL: *llmURL, Key: os.Getenv("EVAL_LLM_KEY"), KeyFile: *keyFile}
	r, err := evals.Local(ctx, evals.Config{Files: all, LLM: llm, Model: *model, Docker: &sandbox.Docker{Socket: *socket}, Image: *image, Network: *network, Sampling: sampling})
	if err != nil {
		return err
	}
	defer r.Close()
	over := ""
	if f := sampling.Fields(); len(f) > 0 {
		over = fmt.Sprintf(", sampling %v over the agents' own", f)
	}
	if *compare != "" {
		return compareCmd(ctx, r, cases, strings.Split(*compare, ","), *target, *runs)
	}
	if *talks {
		play := func(ctx context.Context, m []agentapi.Message) (string, error) {
			a, err := llm.Chat(ctx, *model, m, nil)
			return a.Text(), err
		}
		return talksCmd(ctx, r, held, *runs, *min, *out, play)
	}
	fmt.Printf("%d cases on %s%s, %d runs each unless set\n\n", len(cases), *model, over, *runs)
	var failed []string
	start := time.Now()
	for _, c := range cases {
		n := c.Runs
		if n <= 0 {
			n = *runs
		}
		fmt.Printf("%-14s %-44s ", evals.AgentID(c.Agent), c.Name)
		res := r.Run(ctx, c, n, func(run evals.Run) {
			if len(run.Misses) == 0 {
				fmt.Print("✓")
			} else {
				fmt.Print("✗")
			}
		})
		rate := float64(res.Passed) / float64(max(len(res.Runs), 1))
		bar := *min
		if c.Min > 0 {
			bar = c.Min
		}
		verdict := "ok"
		if bar != *min {
			verdict = fmt.Sprintf("ok (its bar: %.0f%%)", bar*100)
		}
		if rate < bar || len(res.Runs) < n {
			verdict = "FAIL"
			failed = append(failed, c.Name)
		}
		fmt.Printf(" %d/%d %s\n", res.Passed, len(res.Runs), verdict)
		for _, why := range misses(res) {
			fmt.Printf("      %s\n", why)
		}
		for _, n := range unanswered(res) {
			fmt.Printf("      note: %s\n", n)
		}
		var seeds []string
		for _, run := range res.Runs {
			if len(run.Misses) > 0 {
				seeds = append(seeds, fmt.Sprint(run.Seed))
			}
		}
		if len(seeds) > 0 {
			fmt.Printf("      missed with seeds %s (again: -case %q -seed N -runs 1)\n", strings.Join(seeds, ", "), c.Name)
		}
		if *out != "" {
			data, _ := json.MarshalIndent(res, "", "  ")
			name := strings.NewReplacer("/", "-", " ", "-").Replace(evals.AgentID(c.Agent) + "-" + c.Name)
			os.WriteFile(filepath.Join(*out, name+".json"), data, 0o644)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	fmt.Printf("\n%d of %d cases passed, in %s\n", len(cases)-len(failed), len(cases), time.Since(start).Round(time.Second))
	if len(failed) > 0 {
		return fmt.Errorf("eval: failed: %s", strings.Join(failed, ", "))
	}
	return nil
}

// talksCmd holds each conversation runs times and prints what did not
// hold; out, if set, gets each one whole, to be read.
func talksCmd(ctx context.Context, r *evals.Runner, talks []evals.Talk, runs int, min float64, out string, play func(context.Context, []agentapi.Message) (string, error)) error {
	fmt.Printf("%d conversations, %d times each\n\n", len(talks), runs)
	var failed []string
	start := time.Now()
	for _, t := range talks {
		fmt.Printf("%-14s %-48s ", evals.AgentID(t.Agent), t.Name)
		passed := 0
		var why [][]string
		var text strings.Builder
		for i := 1; i <= runs && ctx.Err() == nil; i++ {
			run := r.Talk(ctx, t, int64(i), play)
			why = append(why, run.Misses)
			mark := "✗"
			if len(run.Misses) == 0 {
				mark = "✓"
				passed++
			}
			fmt.Print(mark)
			fmt.Fprintf(&text, "# %s, %d %s\n\n", t.Name, i, mark)
			for _, x := range run.Exchanges {
				fmt.Fprintf(&text, "**%s:** %s\n\n", t.Person, x.Person)
				for _, c := range x.Run.Calls {
					fmt.Fprintf(&text, "- `%s %s`\n", c.Tool, c.Args)
				}
				fmt.Fprintf(&text, "\n**%s:** %s\n\n", t.Agent, x.Run.Answer)
			}
			for _, m := range run.Misses {
				fmt.Fprintf(&text, "- missed: %s\n", m)
			}
			text.WriteString("\n")
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		verdict := "ok"
		if float64(passed) < min*float64(runs) {
			verdict = "FAIL"
			failed = append(failed, t.Name)
		}
		fmt.Printf(" %d/%d %s\n", passed, runs, verdict)
		for _, m := range counted(why) {
			fmt.Printf("      %s\n", m)
		}
		if out != "" {
			name := strings.NewReplacer("/", "-", " ", "-", ",", "").Replace(t.Agent + "-" + t.Name)
			if err := os.WriteFile(filepath.Join(out, name+".md"), []byte(text.String()), 0o644); err != nil {
				return err
			}
		}
	}
	fmt.Printf("\n%d of %d conversations passed, in %s\n", len(talks)-len(failed), len(talks), time.Since(start).Round(time.Second))
	if len(failed) > 0 {
		return fmt.Errorf("eval: failed: %s", strings.Join(failed, "; "))
	}
	return nil
}

// misses are what did not hold, each once, with how often.
func misses(res evals.Result) []string {
	var all [][]string
	for _, run := range res.Runs {
		all = append(all, run.Misses)
	}
	return counted(all)
}

// counted are the misses of several runs, each once, with how often.
func counted(all [][]string) []string {
	count := map[string]int{}
	var order []string
	for _, run := range all {
		for _, m := range run {
			if count[m] == 0 {
				order = append(order, m)
			}
			count[m]++
		}
	}
	var out []string
	for _, m := range order {
		if len(m) > 300 {
			m2 := m[:300] + "…"
			out = append(out, fmt.Sprintf("%d× %s", count[m], m2))
			continue
		}
		out = append(out, fmt.Sprintf("%d× %s", count[m], m))
	}
	return out
}

// unanswered note the tools called without an answer in the case, with
// how many runs called them.
func unanswered(res evals.Result) []string {
	count := map[string]int{}
	var order []string
	for _, run := range res.Runs {
		for _, t := range run.Unanswered() {
			if count[t] == 0 {
				order = append(order, t)
			}
			count[t]++
		}
	}
	var out []string
	for _, t := range order {
		out = append(out, fmt.Sprintf("%d× called %s, which the case has no answer for (told: not available here)", count[t], t))
	}
	return out
}

// recordCmd lists the recorded turns of file, or prints turn as a case.
func recordCmd(file string, turn int64) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	turns, err := evals.ReadTurns(f)
	if err != nil {
		return err
	}
	if turn != 0 {
		out, err := evals.Record(turns, turn)
		if err != nil {
			return err
		}
		os.Stdout.Write(out)
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "TURN\tAGENT\tPERSON\tSTATUS\tSAID")
	for _, t := range turns {
		if t.Parent != 0 {
			continue // asked by another agent: its answer is in that one's turn
		}
		said := strings.Join(strings.Fields(t.Task), " ")
		if len(said) > 70 {
			said = said[:70] + "…"
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\n", t.ID, t.Agent, t.Person, t.Status, said)
	}
	return w.Flush()
}

// compareCmd runs cases on r's files and on each variant folder, and
// prints the table and the best variant.
func compareCmd(ctx context.Context, r *evals.Runner, cases []evals.Case, variants []string, target string, runs int) error {
	re, err := regexp.Compile(target)
	if err != nil {
		return err
	}
	runners := []*evals.Runner{r}
	names := []string{"base"}
	for _, dir := range variants {
		files, err := readTree(dir)
		if err != nil {
			return err
		}
		runners = append(runners, r.With(files))
		names = append(names, filepath.Base(filepath.Clean(dir)))
	}
	fmt.Printf("%d cases on the base and %d variants, %d runs each unless set\n\n", len(cases), len(variants), runs)
	var rows []evals.Row
	for _, c := range cases {
		n := c.Runs
		if n <= 0 {
			n = runs
		}
		row := evals.Row{Case: c, Targeted: re.MatchString(c.Name)}
		fmt.Printf("%s: %s ", evals.AgentID(c.Agent), c.Name)
		for _, run := range runners {
			res := run.Run(ctx, c, n, nil)
			row.Results = append(row.Results, res)
			fmt.Printf(" %d/%d", res.Passed, len(res.Runs))
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
		fmt.Println()
		rows = append(rows, row)
	}
	fmt.Printf("\n%s\n", evals.Table(rows, names))
	best, why := evals.Best(rows)
	if best > 0 {
		fmt.Printf("Best: %s (%s)\n", names[best], why)
	} else {
		fmt.Printf("Keep the base: %s\n", why)
	}
	return nil
}

// replayCmd prints what the harness makes of turn's events in file, and
// with save writes them as a replay test that expects it.
func replayCmd(file string, turn int64, save string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	turns, err := evals.ReadTurns(f)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(turns, func(t evals.Turn) bool { return t.ID == turn })
	if i < 0 {
		return fmt.Errorf("replay: no turn %d in %s (-record %s lists them)", turn, file, file)
	}
	t := turns[i]
	var evs []sandbox.Event
	if len(t.Events) == 0 || string(t.Events) == "null" || json.Unmarshal(t.Events, &evs) != nil || len(evs) == 0 {
		return fmt.Errorf("replay: turn %d kept no events (turns before replay was built have none)", turn)
	}
	r := agentapi.Replay(evs)
	fmt.Printf("Turn %d of %s, %d events:\n\nanswer:\n%s\n", t.ID, t.Agent, len(evs), r.Answer)
	if r.Steps != "" {
		fmt.Printf("\nsteps before it:\n%s\n", r.Steps)
	}
	if len(r.Next) > 0 {
		fmt.Printf("\nnext steps: %s\n", strings.Join(r.Next, " | "))
	}
	if r.Question != "" {
		fmt.Printf("\nquestion left: %s\n", r.Question)
	}
	if r.Err != "" {
		fmt.Printf("\nerror: %s\n", r.Err)
	}
	if save == "" {
		return nil
	}
	out := map[string]any{
		"about":  fmt.Sprintf("Turn %d of %s (%s): say what of it must hold, and why.", t.ID, t.Agent, t.Status),
		"events": evs,
		"expect": map[string]any{"answer": "^" + regexp.QuoteMeta(strings.TrimSpace(r.Answer)) + "$", "question": regexp.QuoteMeta(r.Question), "err": regexp.QuoteMeta(r.Err), "next": r.Next},
	}
	raw, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(save, append(raw, '\n'), 0o644)
}

// answersCmd says which tool answers of cases the recorded turns under
// path (a file, or a folder of .jsonl files) no longer give. It fails only
// if it cannot read them: an answer that differs is the author's to look
// at (a fake's answer may say less, or name the case's own world).
func answersCmd(cases []evals.Case, path string) error {
	files := []string{path}
	if st, err := os.Stat(path); err != nil {
		return err
	} else if st.IsDir() {
		if files, err = filepath.Glob(filepath.Join(path, "*.jsonl")); err != nil {
			return err
		}
	}
	var turns []evals.Turn
	for _, name := range files {
		f, err := os.Open(name)
		if err != nil {
			return err
		}
		t, err := evals.ReadTurns(f)
		f.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		turns = append(turns, t...)
	}
	fmt.Printf("%d cases' tool answers against %d recorded turns of %d files\n\n", len(cases), len(turns), len(files))
	count := map[string]int{}
	for _, d := range evals.CheckAnswers(cases, turns) {
		count[d.State]++
		which := d.Tool
		if len(d.Case.Tools[d.Tool]) > 1 {
			which = fmt.Sprintf("%s #%d", d.Tool, d.Index+1)
		}
		label := fmt.Sprintf("%s %s: %s", d.Case.Agent, d.Case.Name, which)
		switch d.State {
		case evals.DriftUnseen:
			fmt.Printf("  ?  %s: no recorded call to compare with\n", label)
		case evals.DriftOK:
			fmt.Printf("  ✓  %s\n", label)
		case evals.DriftDiffers:
			of := "calls it matches"
			if d.Any {
				of = "calls of the tool, none matching"
			} else if len(d.Case.Tools[d.Tool][d.Index].When) == 0 {
				of = "calls of the tool"
			}
			fmt.Printf("  ✗  %s: %.0f%% of its words are in no real answer (%d %s); the closest:\n", label, d.Unknown*100, d.Calls, of)
			for _, line := range strings.Split(strings.TrimSpace(shortText(d.Closest, 600)), "\n") {
				fmt.Printf("        | %s\n", line)
			}
		}
	}
	fmt.Printf("\n%d match, %d differ, %d not seen\n", count[evals.DriftOK], count[evals.DriftDiffers], count[evals.DriftUnseen])
	return nil
}

// shortText is s cut to n bytes.
func shortText(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

// floatFlag sets *p from a flag's value.
func floatFlag(p **float64) func(string) error {
	return func(v string) error {
		var f float64
		if _, err := fmt.Sscanf(v, "%g", &f); err != nil {
			return err
		}
		*p = &f
		return nil
	}
}

// readTree reads every file under dir, by its path from dir.
func readTree(dir string) (map[string]string, error) {
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		out[filepath.ToSlash(rel)] = string(data)
		return nil
	})
	return out, err
}
