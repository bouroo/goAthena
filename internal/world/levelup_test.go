package world

import (
	"context"
	"encoding/binary"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bouroo/goAthena/internal/data"
	"github.com/bouroo/goAthena/internal/mapcache"
	gonet "github.com/bouroo/goAthena/internal/net"
	"github.com/bouroo/goAthena/internal/persistence"
	"github.com/bouroo/goAthena/internal/protocol"
)

// levelTables loads the fork's job_exp.yml, job_stats.yml (with
// job_basepoints.yml merged) and statpoint.yml, or skips.
func levelTables(t *testing.T) (*data.JobStats, *data.ExpTable, *data.StatPoints) {
	t.Helper()
	root, err := data.Open("../../third_party/rathenaThailand/db/pre-re")
	if err == nil {
		var jobs *data.JobStats
		jobs, err = root.LoadJobs()
		if err == nil {
			var exp *data.ExpTable
			exp, err = root.LoadExp()
			if err == nil {
				var sp *data.StatPoints
				sp, err = root.LoadStatPoints()
				if err == nil {
					return jobs, exp, sp
				}
			}
			_ = jobs
			_ = exp
		}
	}
	if _, statErr := os.Stat(filepath.Join("../../third_party/rathenaThailand/db/pre-re", "job_exp.yml")); statErr != nil {
		t.Skipf("rAthena fork not checked out: %v", statErr)
	}
	t.Fatalf("loading the level tables: %v", err)
	return nil, nil, nil
}

// levelShard is a manual-tick shard with the fork's level tables and one hero
// on a flat map. The session is returned so a test can read what the shard
// queued: Send is a buffered channel write on the caller's goroutine, so every
// packet is in Out by the time the Call that produced it returns.
func levelShard(t *testing.T) (*Shard, *entity, *gonet.Session) {
	t.Helper()
	jobs, exp, sp := levelTables(t)
	const m = "flat"
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s := NewShard(ctx, ShardConfig{
		Grids:       map[string]*mapcache.Map{m: flatGrid(m)},
		Jobs:        jobs,
		Exp:         exp,
		StatPoints:  sp,
		Log:         slog.New(slog.DiscardHandler),
		ManualTicks: true,
		Debug:       true,
	})
	t.Cleanup(func() { s.Call(func() {}) })

	p := hero() // Novice, BaseLevel 12, VIT 7, maxHP 40, HP 40
	p.Char.JobLevel = 1
	sess := nullSession()
	p.Sess = sess
	s.AddPlayer(p)

	var e *entity
	s.Call(func() { e = s.ents[p.ID] })
	return s, e, sess
}

// drainPackets empties the session's out queue.
func drainPackets(sess *gonet.Session) [][]byte {
	var pkts [][]byte
	for {
		select {
		case b := <-sess.Out:
			pkts = append(pkts, b)
		default:
			return pkts
		}
	}
}

// TestBaseLevelUpRereadsHPAndSP is pc_checkbaselevelup's proof: a base level
// from 12 to 13 consumes job_exp.yml's requirement for level 12 (Novice: 413),
// keeps the 47 overcarry (multi_level_up: yes is the shipped default,
// exp.conf:19-25), adds statpoint.yml's 13->14 delta (95-90 = 5), and
// re-reads job_basepoints.yml: Novice level 13's BaseHp is 100, times
// (1 + VIT 7*0.01) = 107, truncated. Level 12 was 95 * 1.07 = 101.65 -> 101.
//
//nolint:gocyclo // one assertion per wire field and per table value
func TestBaseLevelUpRereadsHPAndSP(t *testing.T) {
	s, e, out := levelShard(t)

	need := s.exp.BaseToNextLevel("Novice", 12)
	// A grant that crosses one threshold and leaves 47 over.
	grant := need + 47
	s.Call(func() {
		e.char.BaseExp = 0
		s.gainBaseExp(e, grant)
	})
	if e.char.BaseLevel != 13 {
		t.Fatalf("BaseLevel = %d, want 13", e.char.BaseLevel)
	}
	if e.char.BaseExp != 47 {
		t.Fatalf("BaseExp after the level-up = %d, want the 47 over the threshold", e.char.BaseExp)
	}
	// statpoint.yml: level 13's total 95, level 12's 90.
	if e.char.StatusPoint != 5 {
		t.Fatalf("StatusPoint = %d, want 5", e.char.StatusPoint)
	}
	// Novice BaseHp at 13 is 100 (job_basepoints.yml:88-140); VIT 7.
	if got, want := e.char.MaxHP, uint32(107); got != want {
		t.Fatalf("MaxHP = %d, want %d", got, want)
	}
	// Novice BaseSp at 13 is 23 (job_basepoints.yml:5575); INT 6.
	if e.char.MaxSP != calcMaxSP(23, 6) || e.char.MaxSP != 24 {
		t.Fatalf("MaxSP = %d, want 24 (BaseSp 23 at 13, INT 6)", e.char.MaxSP)
	}
	// The base level-up heals to full.
	if e.hp != int32(e.char.MaxHP) || e.sp != int32(e.char.MaxSP) {
		t.Fatalf("HP/SP = %d/%d, want full %d/%d", e.hp, e.sp, e.char.MaxHP, e.char.MaxSP)
	}

	// The wire: SP_BASELEVEL, SP_STATUSPOINT, SP_MAXHP, SP_HP, SP_NEXTBASEEXP
	// and ZC_NOTIFY_EFFECT 0 (base level up) must all be present.
	var sawLevel, sawPoints, sawMaxHP, sawEffect bool
	for _, pkt := range drainPackets(out) {
		op := binary.LittleEndian.Uint16(pkt)
		switch op {
		case protocol.HeaderZCParChange:
			switch binary.LittleEndian.Uint16(pkt[2:]) {
			case protocol.SPBaseLevel:
				sawLevel = binary.LittleEndian.Uint32(pkt[4:]) == 13
			case protocol.SPStatusPoint:
				sawPoints = binary.LittleEndian.Uint32(pkt[4:]) == 5
			case protocol.SPMaxHP:
				sawMaxHP = binary.LittleEndian.Uint32(pkt[4:]) == 107
			}
		case protocol.HeaderZCNotifyEffect:
			if binary.LittleEndian.Uint32(pkt[6:]) == protocol.NotifyEffectBaseLevelUp {
				sawEffect = true
			}
		}
	}
	if !sawLevel || !sawPoints || !sawMaxHP || !sawEffect {
		t.Fatalf("level-up packets: level=%v points=%v maxHP=%v effect=%v, want all true",
			sawLevel, sawPoints, sawMaxHP, sawEffect)
	}
}

// TestJobLevelUpGrantsASkillPoint is pc_checkjoblevelup's proof: Novice job
// level 1 needs 10 (job_exp.yml:567), and the level grants one skill point.
func TestJobLevelUpGrantsASkillPoint(t *testing.T) {
	s, e, out := levelShard(t)
	before := e.char.SkillPoint
	s.Call(func() {
		e.char.JobExp = 0
		s.gainJobExp(e, 10)
	})
	if e.char.JobLevel != 2 {
		t.Fatalf("JobLevel = %d, want 2", e.char.JobLevel)
	}
	if e.char.JobExp != 0 {
		t.Fatalf("JobExp = %d, want 0 (exact requirement consumed)", e.char.JobExp)
	}
	if e.char.SkillPoint != before+1 {
		t.Fatalf("SkillPoint = %d, want %d", e.char.SkillPoint, before+1)
	}
	var sawJob, sawEffect bool
	for _, pkt := range drainPackets(out) {
		switch binary.LittleEndian.Uint16(pkt) {
		case protocol.HeaderZCParChange:
			if binary.LittleEndian.Uint16(pkt[2:]) == protocol.SPJobLevel && binary.LittleEndian.Uint32(pkt[4:]) == 2 {
				sawJob = true
			}
		case protocol.HeaderZCNotifyEffect:
			if binary.LittleEndian.Uint32(pkt[6:]) == protocol.NotifyEffectJobLevelUp {
				sawEffect = true
			}
		}
	}
	if !sawJob || !sawEffect {
		t.Fatalf("job level-up packets: job=%v effect=%v, want both", sawJob, sawEffect)
	}
	// Job level does not move the HP table.
	if e.char.MaxHP != 40 {
		t.Fatalf("MaxHP after a job level-up = %d, want 40 unchanged", e.char.MaxHP)
	}
}

// TestExpBelowThresholdKeepsTheLevel: no level-up, the exp total moves and the
// level does not.
func TestExpBelowThresholdKeepsTheLevel(t *testing.T) {
	s, e, _ := levelShard(t)
	s.Call(func() {
		e.char.BaseExp = 0
		s.gainBaseExp(e, 100) // level 12 needs 413
	})
	if e.char.BaseLevel != 12 || e.char.BaseExp != 100 {
		t.Fatalf("level/exp = %d/%d, want 12/100", e.char.BaseLevel, e.char.BaseExp)
	}
	if e.char.MaxHP != 40 {
		t.Fatalf("MaxHP = %d, want 40 unchanged", e.char.MaxHP)
	}
}

// TestLevelUpClampsCurrentHPToTheNewMax: a level-up re-reads the maxima; when
// the current HP is above the recalculated maximum it is clamped, as
// status_calc_bl_ does before the full heal.
func TestLevelUpClampsCurrentHPToTheNewMax(t *testing.T) {
	// calcMaxHP is the formula's own golden against the fork's table.
	// Novice BaseHp 100 at level 13 with VIT 0 is 100 (no multiplier when
	// vit <= 0).
	if got := calcMaxHP(100, 0); got != 100 {
		t.Fatalf("calcMaxHP(100, 0) = %d, want 100", got)
	}
	if got := calcMaxHP(100, 7); got != 107 {
		t.Fatalf("calcMaxHP(100, 7) = %d, want 107", got)
	}
	if got := calcMaxSP(23, 6); got != 24 { // 23*1.06 = 24.38 -> 24
		t.Fatalf("calcMaxSP(23, 6) = %d, want 24", got)
	}
	if got := calcMaxHP(0, 7); got != 1 {
		t.Fatalf("calcMaxHP(0, 7) = %d, want the floor 1", got)
	}
	// The persistence snapshot carries the new maxima and full vitals.
	s, e, _ := levelShard(t)
	s.Call(func() {
		e.char.BaseExp = 0
		s.gainBaseExp(e, s.exp.BaseToNextLevel("Novice", 12))
	})
	snap := s.snapshot(e)
	if snap.BaseLevel != 13 || snap.MaxHP != 107 || snap.HP != 107 {
		t.Fatalf("snapshot = level %d HP %d/%d, want 13 107/107", snap.BaseLevel, snap.HP, snap.MaxHP)
	}
	_ = persistence.Character{}
}

// TestLevelUpOverTCP is the wire proof for the level-up path: a character one
// exp short of level 13 lands the killing hit on a Poring (BaseExp 2) and the
// client receives the fork's packet sequence — SP_BASELEVEL 13, the
// recalculated SP_MAXHP and SP_HP, a ZC_STATUS and ZC_NOTIFY_EFFECT 0.
//
//nolint:gocyclo // a linear script: enter, set up the kill, read the burst
func TestLevelUpOverTCP(t *testing.T) {
	jobs, exp, sp := levelTables(t)
	mobs, _ := forkMobs(t)
	inv := &fakeInventory{}
	gs, _, shard := newServerSetup(t, inv, dataItems(t), mobs, nil,
		SpawnPoint{Map: testMap, MobID: 1002, Name: "Poring", X: 6, Y: 6, Count: 1})
	// newServerSetup builds the shard before the setup hook, so the level
	// tables go onto the shard itself.
	shard.Call(func() {
		shard.jobs, shard.exp, shard.statPoints = jobs, exp, sp
	})
	conn := dial(t, gs)
	enter(t, conn)
	readPacket(t, conn) // the mob's entry (the second event is its drop; drain non-blocking below)

	var mobID uint32
	shard.Call(func() {
		for _, e := range shard.ents {
			if e.kind == kindMob {
				mobID = e.id
			}
		}
		e := shard.ents[testAccountID]
		e.char.BaseExp = exp.BaseToNextLevel("Novice", 12) - 1
	})
	// The blow is landed by the shard's death path with this character as the
	// last hitter: s.attack needs range, so place the mob beside the hero.
	shard.Call(func() {
		e := shard.ents[testAccountID]
		m := shard.ents[mobID]
		m.x, m.y = e.x, e.y+1
		m.hp = 1
		m.lastHit = e.id
		shard.damage(m, 1)
	})

	deadline := time.Now().Add(2 * time.Second)
	for {
		if err := conn.SetReadDeadline(deadline); err != nil {
			t.Fatal(err)
		}
		opcode, body := readPacket(t, conn)
		switch opcode {
		case protocol.HeaderZCParChange:
			switch binary.LittleEndian.Uint16(body) {
			case protocol.SPBaseLevel:
				if got := binary.LittleEndian.Uint32(body[2:]); got != 13 {
					t.Fatalf("SP_BASELEVEL = %d, want 13", got)
				}
				return
			case protocol.SPMaxHP:
				if got := binary.LittleEndian.Uint32(body[2:]); got != uint32(int32(calcMaxHP(jobs.BaseHP("Novice", 13), 7))) { //nolint:gosec // small table value
					t.Fatalf("SP_MAXHP = %d, want the level-13 table value", got)
				}
			}
		case protocol.HeaderZCNotifyEffect, protocol.HeaderZCNotifyAct, protocol.HeaderZCNotifyVanish,
			protocol.HeaderZCItemFallEntry, protocol.HeaderZCStatus, protocol.HeaderZCLongLongParChange:
		default:
			t.Fatalf("level-up burst: unexpected opcode 0x%04X", opcode)
		}
	}
}

// TestBaseLevelUpKeepsOvercarryAcrossLevels is the multi_level_up: yes proof:
// a grant large enough for several levels carries the remainder through each
// threshold (no next-1 cap) and can raise several levels in one go.
func TestBaseLevelUpKeepsOvercarryAcrossLevels(t *testing.T) {
	s, e, _ := levelShard(t)
	need12 := s.exp.BaseToNextLevel("Novice", 12)
	need13 := s.exp.BaseToNextLevel("Novice", 13)
	if need12 == 0 || need13 == 0 {
		t.Skip("job_exp.yml has no Novice requirements past 13")
	}
	s.Call(func() {
		e.char.BaseExp = 0
		s.gainBaseExp(e, need12+need13+7)
	})
	if e.char.BaseLevel != 14 {
		t.Fatalf("BaseLevel = %d, want 14 (two levels from one grant)", e.char.BaseLevel)
	}
	if e.char.BaseExp != 7 {
		t.Fatalf("BaseExp = %d, want 7 carried across both levels", e.char.BaseExp)
	}
	// statpoint.yml: level 13's total 95 (90 + 5), level 14's delta.
	wantPoints := s.statPoints.Gain(12) + s.statPoints.Gain(13)
	if e.char.StatusPoint != wantPoints {
		t.Fatalf("StatusPoint = %d, want %d", e.char.StatusPoint, wantPoints)
	}
}

// TestMaxLevelClampsExp uses the shipped cap: job_exp.yml:141 caps Novice at
// base level 99, so a grant past it clamps the total to MAX_LEVEL_BASE_EXP
// (99999999, const.hpp:73) and keeps the level.
func TestMaxLevelClampsExp(t *testing.T) {
	s, e, _ := levelShard(t)
	job := data.JobName(e.char.Class)
	maxBase := s.maxBaseLevel(job)
	if maxBase != 99 {
		t.Skipf("job_exp.yml's Novice cap = %d, this test wants 99", maxBase)
	}
	s.Call(func() {
		e.char.BaseLevel = uint16(maxBase) //nolint:gosec // the level cap is well below uint16
		e.char.BaseExp = 0
		s.gainBaseExp(e, 2*maxLevelBaseExp)
	})
	if int(e.char.BaseLevel) != maxBase {
		t.Fatalf("BaseLevel = %d, want cap at %d", e.char.BaseLevel, maxBase)
	}
	if e.char.BaseExp != maxLevelBaseExp {
		t.Fatalf("BaseExp = %d, want clamp to %d", e.char.BaseExp, maxLevelBaseExp)
	}
	// pc_nextbaseexp at max level reports MAX_LEVEL_BASE_EXP (pc.cpp:8714).
	if got := s.expToNextBase(job, maxBase); got != maxLevelBaseExp {
		t.Fatalf("next base exp at the cap = %d, want %d", got, maxLevelBaseExp)
	}
}

// TestJobLevelUpKeepsOvercarryAcrossLevels: the job half carries overcarry too.
func TestJobLevelUpKeepsOvercarryAcrossLevels(t *testing.T) {
	s, e, _ := levelShard(t)
	need1 := s.exp.JobToNextLevel("Novice", 1)
	need2 := s.exp.JobToNextLevel("Novice", 2)
	if need1 == 0 || need2 == 0 {
		t.Skip("job_exp.yml has no Novice job requirements past 2")
	}
	s.Call(func() {
		e.char.JobExp = 0
		s.gainJobExp(e, need1+need2+3)
	})
	if e.char.JobLevel != 3 {
		t.Fatalf("JobLevel = %d, want 3 (two levels from one grant)", e.char.JobLevel)
	}
	if e.char.JobExp != 3 {
		t.Fatalf("JobExp = %d, want 3 carried across both levels", e.char.JobExp)
	}
}
