// Command loadgen drives N concurrent client sessions through the
// login→char→map spine against a running server and reports the per-stage
// latency. It is the M10 load generator: the run holds the connections for
// -duration, sends the keepalive at -rate, and exits 1 when any session
// failed or a stage p95 exceeded -budget-p95.
//
//	go run ./cmd/loadgen -users 50 -duration 30s -budget-p95 500ms
package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/bouroo/goAthena/internal/loadgen"
)

func main() {
	loginAddr := flag.String("login", "127.0.0.1:6900", "login server address")
	charAddr := flag.String("char", "127.0.0.1:6121", "char server address")
	mapAddr := flag.String("map", "127.0.0.1:5121", "map server address")
	users := flag.Int("users", 50, "concurrent sessions")
	duration := flag.Duration("duration", 30*time.Second, "how long each session holds its connection open")
	accountPrefix := flag.String("account-prefix", "loadgen", "account name template: session i uses <prefix>i")
	password := flag.String("password", "secret", "account password")
	budgetP95 := flag.Duration("budget-p95", 0, "fail the run when a stage p95 exceeds this (0 disables)")
	asJSON := flag.Bool("json", false, "write the machine-readable summary to stdout")
	rate := flag.Int("rate", 1, "keepalive frames per second a held connection sends")
	stopAfter := flag.String("stop-after", "map", "where the session flow ends: login, char or map")
	flag.Parse()

	stop, err := loadgen.ParseStopAfter(*stopAfter)
	if err != nil {
		fmt.Fprintln(os.Stderr, "loadgen:", err)
		os.Exit(2)
	}

	// The limit is the library's exported MaxRate: one source of truth, so the
	// CLI and loadgen.Run can never drift apart.
	if *rate > loadgen.MaxRate {
		fmt.Fprintf(os.Stderr, "loadgen: -rate %d exceeds the maximum %d frames per second\n", *rate, loadgen.MaxRate)
		os.Exit(2)
	}

	summary := loadgen.Run(loadgen.Options{
		LoginAddr:     *loginAddr,
		CharAddr:      *charAddr,
		MapAddr:       *mapAddr,
		Users:         *users,
		Duration:      *duration,
		AccountPrefix: *accountPrefix,
		Password:      *password,
		BudgetP95:     *budgetP95,
		Rate:          *rate,
		StopAfter:     stop,
	})

	if *asJSON {
		if err := summary.WriteJSON(os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "loadgen:", err)
			os.Exit(2)
		}
	} else {
		summary.WriteTable(os.Stdout)
	}

	if summary.Failed() {
		os.Exit(1)
	}
}
