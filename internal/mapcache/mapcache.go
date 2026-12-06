// Package mapcache reads rAthena's db/pre-re/map_cache.dat, the packed walkable
// grid every map server needs before it can accept a CZ_ENTER.
//
// Format, from src/tool/mapcache.cpp and src/map/map.cpp:
//
//	main_header { uint32 file_size; uint16 map_count; /* 2 bytes padding */ }
//	per map:    { char name[12]; int16 xs, ys; int32 len; } + zlib(deflate) cells
//
// All integers little-endian; cells are one byte each, row-major, each holding
// a GAT type that map_gat2cell translates into walkable/shootable/water.
package mapcache

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"unsafe"
)

const (
	// MaxMapSize is MAX_MAP_SIZE from src/map/map.hpp: larger maps are rejected
	// exactly as rAthena rejects them.
	MaxMapSize = 512 * 512
	nameLen    = 12
	// headerLen is sizeof(struct map_cache_main_header): 4+2 rounded up to 4.
	headerLen = 8
	infoLen   = nameLen + 2 + 2 + 4
)

// Cell flags, matching map_gat2cell.
type Cell uint8

// Walkable and Shootable report the flags map_gat2cell sets for this GAT type.
func (c Cell) Walkable() bool {
	switch c {
	case 0, 2, 3, 4, 6:
		return true
	}
	return false
}

// Shootable is true for everything except a solid wall (type 1).
func (c Cell) Shootable() bool { return c != 1 }

// Water is true only for walkable water (type 3).
func (c Cell) Water() bool { return c == 3 }

// Map is one decoded map grid.
type Map struct {
	Name string
	Xs   int16
	Ys   int16
	// Cells is row-major, index x + y*Xs, exactly as the cache stores it.
	Cells []Cell
}

// At returns the cell at x,y, or a wall when out of bounds.
func (m *Map) At(x, y int) Cell {
	if x < 0 || y < 0 || x >= int(m.Xs) || y >= int(m.Ys) {
		return 1
	}
	return m.Cells[x+y*int(m.Xs)]
}

// Walkable reports whether a position can be entered.
func (m *Map) Walkable(x, y int) bool { return m.At(x, y).Walkable() }

// Cache is a whole map_cache.dat: names plus lazily decoded grids.
type Cache struct {
	raw   []byte
	index map[string]entry
	// order preserves file order for deterministic iteration.
	order []string
}

type entry struct {
	name string
	xs   int16
	ys   int16
	off  int // offset of the compressed block
	clen int
}

// Open reads and indexes a map_cache.dat without decompressing any grid.
func Open(path string) (*Cache, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // operator-configured data root
	if err != nil {
		return nil, err
	}
	return Parse(raw)
}

// Parse indexes an in-memory map_cache.dat.
func Parse(raw []byte) (*Cache, error) {
	if len(raw) < headerLen {
		return nil, errors.New("mapcache: file shorter than header")
	}
	fileSize := binary.LittleEndian.Uint32(raw[0:4])
	mapCount := binary.LittleEndian.Uint16(raw[4:6])
	if int(fileSize) != len(raw) {
		return nil, fmt.Errorf("mapcache: header says %d bytes, file is %d", fileSize, len(raw))
	}

	c := &Cache{raw: raw, index: make(map[string]entry, mapCount)}
	p := headerLen
	for range int(mapCount) {
		if p+infoLen > len(raw) {
			return nil, fmt.Errorf("mapcache: truncated map info at offset %d", p)
		}
		var e entry
		name := raw[p : p+nameLen]
		if i := bytes.IndexByte(name, 0); i >= 0 {
			name = name[:i]
		}
		e.name = string(name)
		e.xs = int16(binary.LittleEndian.Uint16(raw[p+12:]))        //nolint:gosec // cache stores signed dimensions
		e.ys = int16(binary.LittleEndian.Uint16(raw[p+14:]))        //nolint:gosec // cache stores signed dimensions
		e.clen = int(int32(binary.LittleEndian.Uint32(raw[p+16:]))) //nolint:gosec // checked below against the file length
		p += infoLen

		if e.clen < 0 || p+e.clen > len(raw) {
			return nil, fmt.Errorf("mapcache: map %q has bad compressed length %d", e.name, e.clen)
		}
		e.off = p
		p += e.clen

		c.index[e.name] = e
		c.order = append(c.order, e.name)
	}
	return c, nil
}

// Len reports how many maps the cache holds.
func (c *Cache) Len() int { return len(c.order) }

// Has reports whether a map is in the cache.
func (c *Cache) Has(name string) bool {
	_, ok := c.index[name]
	return ok
}

// Names returns map names in file order.
func (c *Cache) Names() []string { return c.order }

// Load decodes one map grid.
func (c *Cache) Load(name string) (*Map, error) {
	e, ok := c.index[name]
	if !ok {
		return nil, fmt.Errorf("mapcache: map %q not in cache", name)
	}
	if e.xs <= 0 || e.ys <= 0 {
		return nil, fmt.Errorf("mapcache: map %q has invalid size %dx%d", name, e.xs, e.ys)
	}
	size := int(e.xs) * int(e.ys)
	if size > MaxMapSize {
		return nil, fmt.Errorf("mapcache: map %q exceeds MAX_MAP_SIZE (%d > %d)", name, size, MaxMapSize)
	}

	zr, err := zlib.NewReader(bytes.NewReader(c.raw[e.off : e.off+e.clen]))
	if err != nil {
		return nil, fmt.Errorf("mapcache: map %q: %w", name, err)
	}
	defer func() { _ = zr.Close() }()

	cells := make([]Cell, size)
	if _, err := io.ReadFull(zr, toBytes(cells)); err != nil {
		return nil, fmt.Errorf("mapcache: map %q: inflate: %w", name, err)
	}
	return &Map{Name: e.name, Xs: e.xs, Ys: e.ys, Cells: cells}, nil
}

// toBytes reinterprets a Cell slice without copying, so inflate writes directly
// into the grid.
func toBytes(c []Cell) []byte {
	if len(c) == 0 {
		return nil
	}
	return unsafe.Slice((*byte)(unsafe.Pointer(&c[0])), len(c)) //nolint:gosec // Cell is a defined byte type
}
