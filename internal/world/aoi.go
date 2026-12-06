package world

import "sort"

// AreaSize is the half-width of the square a client sees, in cells: rAthena's
// AREA_SIZE (src/map/map.hpp:66, value from conf/battle/client.conf:39). Every
// AREA or AREA_WOS send uses x ± AREA_SIZE inclusive (clif_send,
// src/map/clif.cpp:400), so an entity at x+AreaSize is visible and one at
// x+AreaSize+1 is not.
const AreaSize = 14

// blockSize is rAthena's BLOCK_SIZE (src/map/map.cpp:120). The fork keys its
// block grid by 8×8 cells; v1 keeps the same bucket size, so a bucket holds the
// same set a fork block list would.
const blockSize = 8

// cell is one map position.
type cell struct{ x, y uint16 }

// bucket is a block-grid key.
type bucket struct{ x, y int }

func bucketOf(x, y int) bucket { return bucket{x: x / blockSize, y: y / blockSize} }

// grid indexes entity ids by the block they stand on, plus the reverse lookup
// that keeps removal exact. rAthena reaches the same shape through
// map_addblock's block list (src/map/map.cpp) and map_foreachinarea.
//
// A grid belongs to one map and is touched only by the shard goroutine.
type grid struct {
	buckets map[bucket][]uint32
	at      map[uint32]bucket
}

func newGrid() *grid {
	return &grid{buckets: make(map[bucket][]uint32), at: make(map[uint32]bucket)}
}

// add indexes an entity at x,y; re-adding moves it.
func (g *grid) add(id uint32, x, y int) {
	if _, ok := g.at[id]; ok {
		g.move(id, x, y)
		return
	}
	b := bucketOf(x, y)
	g.buckets[b] = append(g.buckets[b], id)
	g.at[id] = b
}

// move re-indexes an entity that stepped to a new cell.
func (g *grid) move(id uint32, x, y int) {
	from, ok := g.at[id]
	if !ok {
		g.add(id, x, y)
		return
	}
	to := bucketOf(x, y)
	if from == to {
		return
	}
	g.drop(from, id)
	g.buckets[to] = append(g.buckets[to], id)
	g.at[id] = to
}

// remove drops an entity from the index.
func (g *grid) remove(id uint32) {
	from, ok := g.at[id]
	if !ok {
		return
	}
	g.drop(from, id)
	delete(g.at, id)
}

func (g *grid) drop(b bucket, id uint32) {
	ids := g.buckets[b]
	for i, v := range ids {
		if v != id {
			continue
		}
		ids[i] = ids[len(ids)-1]
		ids = ids[:len(ids)-1]
		if len(ids) == 0 {
			delete(g.buckets, b)
		} else {
			g.buckets[b] = ids
		}
		return
	}
}

// around returns the ids inside the square [x-r, x+r] × [y-r, y+r], sorted so a
// packet burst has the same order on every run. The bucket scan is a superset;
// positions are compared here because a bucket holds many cells. That is
// map_foreachinarea's shape too: walk the blocks, then keep bl->x/bl->y inside
// the requested rectangle (src/map/map.cpp).
func (g *grid) around(x, y, r int) []uint32 {
	var out []uint32
	bx0, bx1 := (x-r)/blockSize, (x+r)/blockSize
	by0, by1 := (y-r)/blockSize, (y+r)/blockSize
	for by := by0; by <= by1; by++ {
		for bx := bx0; bx <= bx1; bx++ {
			out = append(out, g.buckets[bucket{x: bx, y: by}]...)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// aroundExact is around with positions checked. The grid can only compare cells
// it knows, so callers that need the exact square pass the entity table's
// positions; see Shard.near.
func (g *grid) aroundExact(x, y, r int, at func(id uint32) (int, int, bool)) []uint32 {
	ids := g.around(x, y, r)
	out := ids[:0]
	for _, id := range ids {
		ex, ey, ok := at(id)
		if !ok || !withinAreaInt(x, y, ex, ey, r) {
			continue
		}
		out = append(out, id)
	}
	return out
}

// withinAreaInt is the square test at an arbitrary radius; AREA_SIZE is only the
// value clif_send uses.
func withinAreaInt(x, y, ox, oy, r int) bool {
	dx, dy := x-ox, y-oy
	if dx < 0 {
		dx = -dx
	}
	if dy < 0 {
		dy = -dy
	}
	return dx <= r && dy <= r
}
