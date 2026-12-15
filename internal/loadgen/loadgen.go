// Package loadgen drives N concurrent client sessions through the
// login→char→map spine against a running server and measures the latency of
// each stage. It is the M10 load generator: the plan's completion bar is
// "loadgen holds N conns p95 frame latency budget", so the summary carries
// p50/p95/p99 per stage plus the total session time, and the run fails when
// the p95 exceeds the budget or any session failed.
//
// The wire format is the one cmd/e2e proves: the frame helpers in wire.go are
// copied verbatim from cmd/e2e/main.go and the packet bodies below use the
// same byte layouts, cited per encoder.
package loadgen

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bouroo/goAthena/internal/protocol"
)

// Stage is one measured step of the session flow.
type Stage int

// The stages, in flow order. StageTotal is the whole session: from the first
// dial to the end of the hold.
const (
	StageLogin Stage = iota
	StageChar
	StageMap
	StageTotal

	stageCount = 4
)

func (s Stage) String() string {
	switch s {
	case StageLogin:
		return "login"
	case StageChar:
		return "char"
	case StageMap:
		return "map"
	case StageTotal:
		return "total"
	default:
		return fmt.Sprintf("stage(%d)", int(s))
	}
}

// StopAfter is where the session flow ends.
type StopAfter int

// The stop points: the flow ends after the login accept, after the char
// handoff, or after the map stand entry.
const (
	StopLogin StopAfter = iota
	StopChar
	StopMap
)

// ParseStopAfter maps the -stop-after flag value.
func ParseStopAfter(s string) (StopAfter, error) {
	switch strings.ToLower(s) {
	case "login":
		return StopLogin, nil
	case "char":
		return StopChar, nil
	case "map", "":
		return StopMap, nil
	default:
		return StopMap, fmt.Errorf("loadgen: unknown -stop-after %q (login, char, map)", s)
	}
}

// Options configures one load run.
type Options struct {
	// LoginAddr, CharAddr and MapAddr are the three role endpoints.
	LoginAddr string
	CharAddr  string
	MapAddr   string

	// Users is the number of concurrent sessions.
	Users int
	// Duration is how long each held connection stays open after its flow
	// completed.
	Duration time.Duration
	// AccountPrefix and Password are the credential template: session i logs
	// in as AccountPrefix+i. Each concurrent session needs its own account
	// because the session store is keyed by account: a second concurrent
	// claim of one account's session overwrites the first (session.Memory
	// keys by AccountID), and the char role would refuse the clash.
	AccountPrefix string
	Password      string

	// BudgetP95 fails the run when a measured stage's p95 exceeds it. Zero
	// means no budget.
	BudgetP95 time.Duration
	// Rate is the keepalive frames per second a held map connection sends:
	// CZ_TICK_SEND (0x0363), which the map role answers with ZC_NOTIFY_TIME
	// (internal/world/world.go:213 dispatches it to handleTick). Zero or
	// negative holds the socket open without sending. A value above MaxRate
	// fails the run: its ticker interval would truncate below one nanosecond.
	Rate int
	// StopAfter is where each session's flow ends.
	StopAfter StopAfter

	// ReadTimeout bounds one protocol read. Zero selects the 5s default the
	// e2e client uses (cmd/e2e/main.go:1578).
	ReadTimeout time.Duration
	// DialTimeout bounds each dial. Zero selects 5s.
	DialTimeout time.Duration
}

// MaxRate bounds the keepalive rate: time.Second/truncate(1/Rate) hits zero
// above a nanosecond per frame, and time.NewTicker panics on a non-positive
// interval. 1e9 keeps the whole int range clear of that divide.
const MaxRate = 1_000_000_000

func (o Options) withDefaults() (Options, error) {
	if o.Rate > MaxRate {
		return Options{}, fmt.Errorf("loadgen: -rate %d exceeds the maximum %d frames per second", o.Rate, MaxRate)
	}
	if o.ReadTimeout <= 0 {
		o.ReadTimeout = 5 * time.Second
	}
	if o.DialTimeout <= 0 {
		o.DialTimeout = 5 * time.Second
	}
	if o.Users <= 0 {
		o.Users = 1
	}
	return o, nil
}

// accountName is the account session i logs in as.
func (o Options) accountName(i int) string {
	return fmt.Sprintf("%s%d", o.AccountPrefix, i)
}

// credential is what the login accept hands the char and map stages: the
// account id, the two login ids the session store holds, and the sex byte.
type credential struct {
	aid      uint32
	loginID1 uint32
	loginID2 uint32
	sex      uint8
}

// charChoice is one character of the list the char stage read.
type charChoice struct {
	id   uint32
	slot uint8
}

// connectBody is the 15-byte CL_CONNECT_CHARACTER body: AID@0, loginID1@4,
// loginID2@8, sex@14 (cmd/e2e/main.go:89-93).
func connectBody(cred credential) []byte {
	out := make([]byte, 15)
	binary.LittleEndian.PutUint32(out[0:], cred.aid)
	binary.LittleEndian.PutUint32(out[4:], cred.loginID1)
	binary.LittleEndian.PutUint32(out[8:], cred.loginID2)
	out[14] = cred.sex
	return out
}

// makeCharBody is the 34-byte CH_MAKE_CHAR body: name, slot, hair colour,
// hair style, job and sex (cmd/e2e/main.go:180-186).
func makeCharBody(name string) []byte {
	out := make([]byte, 34)
	copy(out[0:], name)
	out[24] = 0 // slot
	binary.LittleEndian.PutUint16(out[25:], 0)
	binary.LittleEndian.PutUint16(out[27:], 1)
	binary.LittleEndian.PutUint32(out[29:], 0) // novice
	out[33] = 1
	return out
}

// enterBody is the 17-byte CZ_ENTER body: AID@0, CID@4, authCode@8, tick@12,
// sex@16 (cmd/e2e/main.go:293-298).
func enterBody(cred credential, charID uint32) []byte {
	out := make([]byte, 17)
	binary.LittleEndian.PutUint32(out[0:], cred.aid)
	binary.LittleEndian.PutUint32(out[4:], charID)
	binary.LittleEndian.PutUint32(out[8:], cred.loginID1)
	binary.LittleEndian.PutUint32(out[12:], 1)
	out[16] = cred.sex
	return out
}

// Refusal is a server refusal with its client-visible code: AC_REFUSE_LOGIN's
// uint32 or the map's ZC_REFUSE_ENTER byte.
type Refusal struct {
	Stage Stage
	Code  uint32
}

func (r *Refusal) Error() string {
	return fmt.Sprintf("loadgen: %s refused with code %d", r.Stage, r.Code)
}

// Stats is one stage's latency stats over the successful sessions.
type Stats struct {
	Count int           // successful samples
	Fail  int           // sessions that failed at or before this stage
	Min   time.Duration // fastest successful session
	Max   time.Duration // slowest successful session
	P50   time.Duration //
	P95   time.Duration //
	P99   time.Duration //
}

// Summary is one load run's result.
type Summary struct {
	// Users is the number of sessions started; Held is how many connections
	// were held concurrently at peak — the plan's "holds N conns".
	Users int
	Held  int
	// Duration is the configured hold time.
	Duration time.Duration
	// Stages carries the latency stats per stage, indexed by Stage.
	Stages [stageCount]Stats
	// Failures is the number of sessions that ended with an error.
	Failures int
	// Errors groups the failed sessions by error kind.
	Errors map[string]int
	// BudgetP95 is the budget the run was judged against; zero means none.
	BudgetP95 time.Duration
	// OverBudget names the protocol stages (login, char, map) whose p95
	// exceeded the budget; total is never judged.
	OverBudget []string
	// Elapsed is the wall time of the whole run.
	Elapsed time.Duration
}

// Failed reports whether the run failed: any session error or any stage p95
// over budget.
func (s Summary) Failed() bool { return s.Failures > 0 || len(s.OverBudget) > 0 }

// collector gathers per-stage latencies under a mutex; the sessions run
// concurrently and each records into it as its stages complete.
type collector struct {
	mu      sync.Mutex
	samples [stageCount][]time.Duration
	fail    [stageCount]int
	errors  map[string]int
	held    int
	peak    int
	failed  int
}

func (c *collector) record(stage Stage, d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.samples[stage] = append(c.samples[stage], d)
}

func (c *collector) failStage(stage Stage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fail[stage]++
}

func (c *collector) addError(kind string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.errors[kind]++
	c.failed++
}

// hold moves the concurrent-connection counter and tracks its peak.
func (c *collector) hold(delta int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.held += delta
	if c.held > c.peak {
		c.peak = c.held
	}
}

// percentile returns the p-th percentile (0..100) of samples, nearest-rank.
// An empty slice yields zero.
func percentile(samples []time.Duration, p float64) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	sorted := make([]time.Duration, len(samples))
	copy(sorted, samples)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	rank := int(p / 100 * float64(len(sorted)))
	if rank >= len(sorted) {
		rank = len(sorted) - 1
	}
	return sorted[rank]
}

func statsOf(samples []time.Duration, fail int) Stats {
	s := Stats{Count: len(samples), Fail: fail}
	if len(samples) == 0 {
		return s
	}
	s.P50 = percentile(samples, 50)
	s.P95 = percentile(samples, 95)
	s.P99 = percentile(samples, 99)
	s.Min, s.Max = samples[0], samples[0]
	for _, d := range samples {
		if d < s.Min {
			s.Min = d
		}
		if d > s.Max {
			s.Max = d
		}
	}
	return s
}

// errorKind groups a failed session's error: a protocol refusal carries its
// stage and code, everything else groups by its message.
func errorKind(stage Stage, err error) string {
	var refusal *Refusal
	if errors.As(err, &refusal) {
		return fmt.Sprintf("%s refused (code %d)", stage, refusal.Code)
	}
	return fmt.Sprintf("%s: %v", stage, err)
}

// runSession drives one client session: login, char, map, hold. It records
// each stage's latency into c and returns the session's first error, if any.
func runSession(c *collector, r *reader, o Options, i int) error {
	user := o.accountName(i)
	start := time.Now()

	// Login stage.
	t0 := time.Now()
	cred, err := loginStage(r, o, user)
	if err != nil {
		c.failStage(StageLogin)
		c.addError(errorKind(StageLogin, err))
		return err
	}
	c.record(StageLogin, time.Since(t0))
	if o.StopAfter == StopLogin {
		c.record(StageTotal, time.Since(start))
		return nil
	}

	// Char stage.
	t0 = time.Now()
	choice, err := charStage(r, o, user, *cred)
	if err != nil {
		c.failStage(StageChar)
		c.addError(errorKind(StageChar, err))
		return err
	}
	c.record(StageChar, time.Since(t0))
	if o.StopAfter == StopChar {
		c.record(StageTotal, time.Since(start))
		return nil
	}

	// Map stage.
	t0 = time.Now()
	conn, err := mapStage(r, o, *cred, choice)
	if err != nil {
		c.failStage(StageMap)
		c.addError(errorKind(StageMap, err))
		return err
	}
	c.record(StageMap, time.Since(t0))
	defer func() { _ = conn.Close() }()

	// Hold: keep the map connection open for -duration, sending the keepalive
	// at -rate. The peak counter is the plan's "holds N conns".
	c.hold(+1)
	defer c.hold(-1)
	holdErr := holdConn(r, conn, o)
	c.record(StageTotal, time.Since(start))
	return holdErr
}

// loginStage dials the login role, asks for the salt and logs in. The wire
// sequence is cmd/e2e/main.go:43-80.
func loginStage(r *reader, o Options, user string) (*credential, error) {
	conn, err := net.DialTimeout("tcp", o.LoginAddr, o.DialTimeout)
	if err != nil {
		return nil, fmt.Errorf("dial login: %w", err)
	}
	defer func() { _ = conn.Close() }()

	// Ask for the session salt (cmd/e2e/main.go:50).
	if err := writeFrame(conn, protocol.HeaderCAReqHash, nil); err != nil {
		return nil, fmt.Errorf("salt request: %w", err)
	}
	opcode, _, err := readFrame(r, conn)
	if err != nil {
		return nil, fmt.Errorf("salt reply: %w", err)
	}
	if opcode != protocol.HeaderACAckHash {
		return nil, fmt.Errorf("salt reply opcode = 0x%04X, want 0x%04X", opcode, protocol.HeaderACAckHash)
	}

	// Log in with the clear-text password (cmd/e2e/main.go:63).
	if err := writeFrame(conn, protocol.HeaderCALogin, caLogin(user, o.Password)); err != nil {
		return nil, fmt.Errorf("login: %w", err)
	}
	opcode, body, err := readFrame(r, conn)
	if err != nil {
		return nil, fmt.Errorf("login reply: %w", err)
	}
	switch opcode {
	case protocol.HeaderACAcceptLogin:
		// loginID1@0, AID@4, loginID2@8, sex@42 (cmd/e2e/main.go:76-79).
		return &credential{
			aid:      binary.LittleEndian.Uint32(body[4:]),
			loginID1: binary.LittleEndian.Uint32(body[0:]),
			loginID2: binary.LittleEndian.Uint32(body[8:]),
			sex:      body[42],
		}, nil
	case protocol.HeaderACRefuseLogin:
		return nil, &Refusal{Stage: StageLogin, Code: binary.LittleEndian.Uint32(body)}
	default:
		return nil, fmt.Errorf("login reply opcode = 0x%04X, want 0x%04X", opcode, protocol.HeaderACAcceptLogin)
	}
}

// charStage dials the char role, connects with the login ids, reads the
// character list, creates a character when the account has none, selects the
// first one and reads the zone handoff. The sequence is cmd/e2e/main.go:83-
// 229.
func charStage(r *reader, o Options, user string, cred credential) (*charChoice, error) {
	conn, err := net.DialTimeout("tcp", o.CharAddr, o.DialTimeout)
	if err != nil {
		return nil, fmt.Errorf("dial char: %w", err)
	}
	defer func() { _ = conn.Close() }()

	// CL_CONNECT_CHARACTER (cmd/e2e/main.go:89-93).
	if err := writeFrame(conn, protocol.HeaderCLReqConnect, connectBody(cred)); err != nil {
		return nil, fmt.Errorf("char connect: %w", err)
	}

	// The account echo the char role sends first (cmd/e2e/main.go:98-104).
	echo := make([]byte, 4)
	if err := r.readFull(conn, echo); err != nil {
		return nil, fmt.Errorf("char account echo: %w", err)
	}
	if got := binary.LittleEndian.Uint32(echo); got != cred.aid {
		return nil, fmt.Errorf("char echoed account %d, want %d", got, cred.aid)
	}

	// The slot layout, the list, the page count and the blocked list; the map
	// leg starts only once the whole burst is read (cmd/e2e/main.go:113-164).
	var list []charChoice
	for {
		opcode, body, err := readCharPacket(r, conn)
		if err != nil {
			return nil, fmt.Errorf("char packet: %w", err)
		}
		switch opcode {
		case protocol.HeaderHCAcceptEnter2:
			// Slot layout; ignored beyond proving the burst arrived.
		case protocol.HeaderHCAcceptEnter:
			// HC_ACCEPT_ENTER: (len-23)/175 characters, each CHARACTER_INFO
			// 175 bytes: id@0, slot@138, name@108 (cmd/e2e/main.go:122-137).
			count := (len(body) - 23) / 175
			for i := range count {
				info := body[23+i*175:]
				list = append(list, charChoice{
					id:   binary.LittleEndian.Uint32(info),
					slot: info[138],
				})
			}
		case protocol.HeaderHCBlockCharacter:
			// Last packet of the burst.
			var choice charChoice
			if len(list) == 0 {
				created, err := createCharacter(r, conn, user)
				if err != nil {
					return nil, err
				}
				choice = created
			} else {
				choice = list[0]
			}
			return selectChar(r, conn, choice)
		case protocol.HeaderHCRefuseEnter:
			return nil, &Refusal{Stage: StageChar, Code: uint32(body[0])}
		}
	}
}

// createCharacter makes the first character on an empty account, the way the
// char role expects it (cmd/e2e/main.go:169-205): name, slot, hair colour,
// hair style, job and sex.
func createCharacter(r *reader, conn net.Conn, name string) (charChoice, error) {
	if err := writeFrame(conn, protocol.HeaderCHMakeChar, makeCharBody(name)); err != nil {
		return charChoice{}, fmt.Errorf("create character: %w", err)
	}
	opcode, resp, err := readCharPacket(r, conn)
	if err != nil {
		return charChoice{}, fmt.Errorf("create reply: %w", err)
	}
	switch opcode {
	case protocol.HeaderHCAcceptMakeChar:
		return charChoice{id: binary.LittleEndian.Uint32(resp), slot: resp[138]}, nil
	case protocol.HeaderHCRefuseMakeChar:
		return charChoice{}, &Refusal{Stage: StageChar, Code: uint32(resp[0])}
	default:
		return charChoice{}, fmt.Errorf("create reply opcode = 0x%04X, want 0x%04X", opcode, protocol.HeaderHCAcceptMakeChar)
	}
}

// selectChar selects the character on the open char connection and reads the
// zone handoff (cmd/e2e/main.go:210-224).
func selectChar(r *reader, conn net.Conn, choice charChoice) (*charChoice, error) {
	if err := writeFrame(conn, protocol.HeaderCHSelectChar, []byte{choice.slot}); err != nil {
		return nil, fmt.Errorf("char select: %w", err)
	}
	opcode, body, err := readCharPacket(r, conn)
	if err != nil {
		return nil, fmt.Errorf("char select reply: %w", err)
	}
	if opcode != protocol.HeaderHCNotifyZoneSvr {
		return nil, fmt.Errorf("char select reply opcode = 0x%04X, want 0x%04X", opcode, protocol.HeaderHCNotifyZoneSvr)
	}
	if got := binary.LittleEndian.Uint32(body); got != choice.id {
		return nil, fmt.Errorf("char select CID = %d, want %d", got, choice.id)
	}
	return &choice, nil
}

// mapStage dials the map endpoint, enters, reads the accept and the status
// burst, acknowledges the load end and reads the stand entry. The sequence is
// cmd/e2e/main.go:285-350.
func mapStage(r *reader, o Options, cred credential, choice *charChoice) (net.Conn, error) {
	conn, err := net.DialTimeout("tcp", o.MapAddr, o.DialTimeout)
	if err != nil {
		return nil, fmt.Errorf("dial map: %w", err)
	}

	// CZ_ENTER (cmd/e2e/main.go:293-298).
	if err := writeFrame(conn, protocol.HeaderCZEnter, enterBody(cred, choice.id)); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("map enter: %w", err)
	}

	opcode, body, err := readMapPacket(r, conn)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("map enter reply: %w", err)
	}
	if opcode != protocol.HeaderZCAcceptEnter {
		_ = conn.Close()
		if opcode == protocol.HeaderZCRefuseEnter {
			// The fork's hand-rolled refusal: 23 bytes, error byte at 2
			// (cmd/e2e/main.go:308-311).
			return nil, &Refusal{Stage: StageMap, Code: uint32(body[0])}
		}
		return nil, fmt.Errorf("map enter reply opcode = 0x%04X, want 0x%04X", opcode, protocol.HeaderZCAcceptEnter)
	}

	// sendStatus's burst: 1 ZC_STATUS, 8 ZC_COUPLESTATUS, 9 ZC_PAR_CHANGE, 1
	// ZC_LONGPAR_CHANGE and 4 ZC_LONGLONGPAR_CHANGE (cmd/e2e/main.go:234).
	const burst = 1 + 8 + 9 + 1 + 4
	for i := range burst {
		opcode, _, err = readMapPacket(r, conn)
		if err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("map packet %d: %w", i, err)
		}
		switch opcode {
		case protocol.HeaderZCStatus, protocol.HeaderZCCoupleStatus,
			protocol.HeaderZCParChange, protocol.HeaderZCLongParChange,
			protocol.HeaderZCLongLongParChange:
		default:
			_ = conn.Close()
			return nil, fmt.Errorf("status burst: packet %d has unexpected opcode 0x%04X", i, opcode)
		}
	}

	// The character appears when the client says the map finished loading
	// (cmd/e2e/main.go:339-347). clif_parse_LoadEndAck sends the inventory
	// list first, framed by ZC_INVENTORY_START and ZC_INVENTORY_END.
	if err := writeFrame(conn, protocol.HeaderCZLoadEndAck, nil); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("map load end: %w", err)
	}
	if err := drainItemList(r, conn); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if opcode, _, err = readMapPacket(r, conn); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("stand entry: %w", err)
	}
	if opcode != protocol.HeaderZCNotifyStandEntry {
		_ = conn.Close()
		return nil, fmt.Errorf("after CZ_LOAD_END_ACK: opcode = 0x%04X, want 0x%04X", opcode, protocol.HeaderZCNotifyStandEntry)
	}
	return conn, nil
}

// drainItemList reads one framed list: ZC_INVENTORY_START, its rows, then
// ZC_INVENTORY_END.
func drainItemList(r *reader, conn net.Conn) error {
	for {
		opcode, _, err := readMapPacket(r, conn)
		if err != nil {
			return fmt.Errorf("inventory list: %w", err)
		}
		switch opcode {
		case protocol.HeaderZCInventoryEnd:
			return nil
		case protocol.HeaderZCInventoryStart, protocol.HeaderZCItemListNormal, protocol.HeaderZCItemListEquip:
		default:
			return fmt.Errorf("inventory list: unexpected opcode 0x%04X", opcode)
		}
	}
}

// holdConn keeps the map connection open for Duration. A positive Rate sends
// CZ_TICK_SEND that often and drains the ZC_NOTIFY_TIME answer, so the socket
// buffer never backs up; a non-positive Rate just holds the socket. A read or
// write error fails the session: the connection is no longer healthy.
func holdConn(r *reader, conn net.Conn, o Options) error {
	deadline := time.NewTimer(o.Duration)
	defer deadline.Stop()

	var ticks <-chan time.Time
	// withDefaults rejects rates whose ticker interval would truncate to zero;
	// the interval > 0 guard keeps a hand-built Options from ever reaching
	// NewTicker with a non-positive interval.
	if o.Rate > 0 {
		if interval := time.Second / time.Duration(o.Rate); interval > 0 {
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			ticks = ticker.C
		}
	}

	for {
		select {
		case <-deadline.C:
			return nil
		case <-ticks:
			if err := writeFrame(conn, protocol.HeaderCZTickSend, make([]byte, 4)); err != nil {
				return fmt.Errorf("keepalive: %w", err)
			}
			if _, _, err := readMapPacket(r, conn); err != nil {
				return fmt.Errorf("keepalive reply: %w", err)
			}
		}
	}
}

// Run drives Users concurrent sessions and returns the summary. Every session
// runs to its stop point or its error; nothing is aborted early.
func Run(o Options) Summary {
	d, err := o.withDefaults()
	if err != nil {
		c := &collector{errors: make(map[string]int)}
		c.addError(err.Error())
		return Summary{Failures: 1, Errors: c.errors, BudgetP95: o.BudgetP95}
	}
	o = d
	r := &reader{timeout: o.ReadTimeout}

	c := &collector{errors: make(map[string]int)}
	var wg sync.WaitGroup
	start := time.Now()
	for i := range o.Users {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_ = runSession(c, r, o, i)
		}(i)
	}
	wg.Wait()

	c.mu.Lock()
	summary := Summary{
		Users:     o.Users,
		Held:      c.peak,
		Duration:  o.Duration,
		Failures:  c.failed,
		Errors:    c.errors,
		BudgetP95: o.BudgetP95,
		Elapsed:   time.Since(start),
	}
	for stage := range stageCount {
		summary.Stages[stage] = statsOf(c.samples[stage], c.fail[stage])
	}
	c.mu.Unlock()

	applyBudget(&summary, o.BudgetP95)
	return summary
}

// applyBudget marks the protocol stages (login, char, map) whose p95 exceeded
// the budget. A zero budget marks nothing: the run is then judged by session
// failures alone. The total stage is reported but never judged: it samples the
// whole session wall time, which includes the -duration hold, so any run with
// -duration over -budget-p95 would fail by construction. The budget is a frame
// latency budget, so it applies to protocol stages only.
func applyBudget(s *Summary, budget time.Duration) {
	s.BudgetP95 = budget
	if budget <= 0 {
		return
	}
	for stage := StageLogin; stage <= StageMap; stage++ {
		if s.Stages[stage].P95 > budget {
			s.OverBudget = append(s.OverBudget, stage.String())
		}
	}
}
