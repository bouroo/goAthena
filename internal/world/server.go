package world

import "github.com/bouroo/goAthena/internal/persistence"

// EnsureShard returns the server's shard, building it from the configuration on
// first use. The composition root normally calls it at boot; it is also the
// fallback for a Server built in a test with only Grids and Spawns.
func (s *Server) EnsureShard() *Shard {
	s.shardOnce.Do(func() {
		if s.Shard == nil {
			s.Shard = NewShard(s.context(), s.shardConfig())
		}
	})
	return s.Shard
}

func (s *Server) shardConfig() ShardConfig {
	return ShardConfig{
		Grids:      s.Grids,
		Spawns:     s.Spawns,
		NPCs:       s.NPCs,
		Served:     servedSet(s),
		RespawnMS:  s.RespawnMS,
		DropItem:   s.DropItem,
		DropAmount: s.DropAmount,
		Mobs:       s.Mobs,
		Items:      s.Items,
		Jobs:       s.Jobs,
		Exp:        s.Exp,
		StatPoints: s.StatPoints,
		AttrFix:    s.AttrFix,
		SizeFix:    s.SizeFix,
		Log:        s.Log,
		Persist:    s.persistShard,
		Handoff:    s.redirect,
	}
}

// servedSet is the maps this shard answers for: the configured list, else
// every map it has a grid for.
func servedSet(s *Server) map[string]bool {
	if len(s.Served) > 0 {
		return s.Served
	}
	out := make(map[string]bool, len(s.Grids))
	for name := range s.Grids {
		out[name] = true
	}
	return out
}

// persistShard writes a row the shard handed over on death or on an experience
// grant. It runs on the shard goroutine, so the database write goes to its own
// goroutine: the tick must never wait on MySQL, and deaths are far apart enough
// that one write each is not a fan-out problem.
func (s *Server) persistShard(ch persistence.Character) {
	if s.Characters == nil {
		return
	}
	go func() {
		if err := s.Characters.Save(s.context(), ch); err != nil {
			s.log().Error("save character after combat", "char", ch.CharID, "err", err)
		}
	}()
}
