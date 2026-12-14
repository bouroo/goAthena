package loadgen

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"text/tabwriter"
	"time"
)

// jsonSummary is the -json shape: the summary with durations in milliseconds
// and the stage stats keyed by stage name.
type jsonSummary struct {
	Users      int                  `json:"users"`
	Held       int                  `json:"held_conns"`
	DurationMS int64                `json:"duration_ms"`
	ElapsedMS  int64                `json:"elapsed_ms"`
	Failed     int                  `json:"failed"`
	Stages     map[string]jsonStage `json:"stages"`
	Errors     map[string]int       `json:"errors"`
	BudgetP95  jsonBudget           `json:"budget_p95"`
	OK         bool                 `json:"ok"`
}

type jsonStage struct {
	Count      int   `json:"count"`
	Fail       int   `json:"fail"`
	MinMS      int64 `json:"min_ms"`
	MaxMS      int64 `json:"max_ms"`
	P50MS      int64 `json:"p50_ms"`
	P95MS      int64 `json:"p95_ms"`
	P99MS      int64 `json:"p99_ms"`
	OverBudget bool  `json:"over_budget"`
}

type jsonBudget struct {
	P95MS      int64    `json:"p95_ms"`
	OverBudget []string `json:"over_budget"`
}

func toMillis(d time.Duration) int64 { return d.Milliseconds() }

// WriteJSON writes the machine-readable summary to w.
func (s Summary) WriteJSON(w io.Writer) error {
	out := jsonSummary{
		Users:      s.Users,
		Held:       s.Held,
		DurationMS: toMillis(s.Duration),
		ElapsedMS:  toMillis(s.Elapsed),
		Failed:     s.Failures,
		Stages:     make(map[string]jsonStage, stageCount),
		Errors:     s.Errors,
		BudgetP95:  jsonBudget{P95MS: toMillis(s.BudgetP95), OverBudget: s.OverBudget},
		OK:         !s.Failed(),
	}
	over := make(map[string]bool, len(s.OverBudget))
	for _, name := range s.OverBudget {
		over[name] = true
	}
	for stage := range stageCount {
		name := Stage(stage).String()
		st := s.Stages[stage]
		out.Stages[name] = jsonStage{
			Count: st.Count, Fail: st.Fail,
			MinMS: toMillis(st.Min), MaxMS: toMillis(st.Max),
			P50MS: toMillis(st.P50), P95MS: toMillis(st.P95), P99MS: toMillis(st.P99),
			OverBudget: over[name],
		}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

// WriteTable writes the human-readable summary to w: the held-connection
// count, one row per stage with p50/p95/p99 and min/max, the failure counts
// and the errors grouped by kind.
func (s Summary) WriteTable(w io.Writer) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	// Every write below is best-effort: WriteTable has no error to return
	// and the run verdict travels in the exit code (cmd/loadgen/main.go:61),
	// so a failed summary write changes nothing the program can act on.
	fmt.Fprintf(tw, "connections held concurrently: %d (of %d users, %s)\n", s.Held, s.Users, s.Duration) //nolint:errcheck // best-effort stdout report
	fmt.Fprintf(tw, "run elapsed: %s\n\n", s.Elapsed.Round(time.Millisecond))                             //nolint:errcheck // best-effort stdout report
	fmt.Fprintln(tw, "stage\tok\tfail\tp50\tp95\tp99\tmin\tmax")                                          //nolint:errcheck // best-effort stdout report
	for stage := range stageCount {
		name := Stage(stage).String()
		st := s.Stages[stage]
		mark := ""
		for _, over := range s.OverBudget {
			if over == name {
				mark = "  OVER BUDGET"
			}
		}
		fmt.Fprintf(tw, "%s\t%d\t%d\t%s\t%s\t%s\t%s\t%s%s\n", //nolint:errcheck // best-effort stdout report
			name, st.Count, st.Fail,
			st.P50.Round(time.Microsecond), st.P95.Round(time.Microsecond), st.P99.Round(time.Microsecond),
			st.Min.Round(time.Microsecond), st.Max.Round(time.Microsecond), mark)
	}
	if s.BudgetP95 > 0 {
		fmt.Fprintf(tw, "\np95 budget: %s\n", s.BudgetP95) //nolint:errcheck // best-effort stdout report
	}
	fmt.Fprintf(tw, "\nsessions: %d total, %d failed\n", s.Users, s.Failures) //nolint:errcheck // best-effort stdout report
	if len(s.Errors) > 0 {
		fmt.Fprintln(tw, "errors by kind:") //nolint:errcheck // best-effort stdout report
		kinds := make([]string, 0, len(s.Errors))
		for kind := range s.Errors {
			kinds = append(kinds, kind)
		}
		sort.Strings(kinds)
		for _, kind := range kinds {
			fmt.Fprintf(tw, "  %3dx %s\n", s.Errors[kind], kind) //nolint:errcheck // best-effort stdout report
		}
	}
	if s.Failed() {
		fmt.Fprintln(tw, "\nRESULT: FAIL") //nolint:errcheck // best-effort stdout report
	} else {
		fmt.Fprintln(tw, "\nRESULT: PASS") //nolint:errcheck // best-effort stdout report
	}
	_ = tw.Flush()
}
