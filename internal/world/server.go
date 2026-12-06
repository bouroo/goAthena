package world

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
		Grids:     s.Grids,
		Spawns:    s.Spawns,
		RespawnMS: s.RespawnMS,
		Mobs:      s.Mobs,
		Items:     s.Items,
		Log:       s.Log,
	}
}
