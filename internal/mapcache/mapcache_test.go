package mapcache

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"testing"
)

func buildCache(t *testing.T, maps ...struct {
	name  string
	xs    int16
	ys    int16
	cells []byte
},
) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.Write(make([]byte, headerLen)) // header placeholder
	for _, m := range maps {
		info := make([]byte, infoLen)
		copy(info[0:nameLen], m.name)
		binary.LittleEndian.PutUint16(info[12:], uint16(m.xs))
		binary.LittleEndian.PutUint16(info[14:], uint16(m.ys))

		var z bytes.Buffer
		w := zlib.NewWriter(&z)
		if _, err := w.Write(m.cells); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		binary.LittleEndian.PutUint32(info[16:], uint32(z.Len()))
		buf.Write(info)
		buf.Write(z.Bytes())
	}
	out := buf.Bytes()
	binary.LittleEndian.PutUint32(out[0:], uint32(len(out)))
	binary.LittleEndian.PutUint16(out[4:], uint16(len(maps)))
	return out
}

func TestParseAndLoad(t *testing.T) {
	raw := buildCache(t,
		struct {
			name  string
			xs    int16
			ys    int16
			cells []byte
		}{"prontera", 3, 2, []byte{0, 0, 5, 1, 3, 0}},
	)

	c, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if c.Len() != 1 || !c.Has("prontera") {
		t.Fatalf("index: len=%d has=%v", c.Len(), c.Has("prontera"))
	}
	if c.Has("geffen") {
		t.Fatal("index claims a map that was never added")
	}

	m, err := c.Load("prontera")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if m.Xs != 3 || m.Ys != 2 || len(m.Cells) != 6 {
		t.Fatalf("map = %dx%d with %d cells", m.Xs, m.Ys, len(m.Cells))
	}
	// Row-major: index x + y*Xs.
	if !m.Walkable(0, 0) {
		t.Error("(0,0) type 0 must be walkable")
	}
	if m.Walkable(2, 0) {
		t.Error("(2,0) type 5 is a snipable gap, not walkable")
	}
	if m.Walkable(0, 1) {
		t.Error("(0,1) type 1 is a wall")
	}
	if !m.At(1, 1).Water() {
		t.Error("(1,1) type 3 must be water")
	}
	// Out of bounds reads as a wall rather than panicking.
	if m.Walkable(-1, 0) || m.Walkable(3, 0) {
		t.Error("out of bounds must be a wall")
	}
}

func TestParseRejectsWrongSize(t *testing.T) {
	raw := buildCache(t)
	raw[0]++ // header no longer matches the file length
	if _, err := Parse(raw); err == nil {
		t.Fatal("expected a size mismatch error")
	}
}

func TestLoadRejectsOversizeMap(t *testing.T) {
	raw := buildCache(t, struct {
		name  string
		xs    int16
		ys    int16
		cells []byte
	}{"huge", 512, 513, bytes.Repeat([]byte{0}, 512)})

	c, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	// 512*513 exceeds MAX_MAP_SIZE even though the payload is short: rAthena
	// rejects on dimensions, not on the actual cell count.
	if _, err := c.Load("huge"); err == nil {
		t.Fatal("expected MAX_MAP_SIZE rejection")
	}
}

func TestRealMapCache(t *testing.T) {
	c, err := Open("../../third_party/rathenaThailand/db/pre-re/map_cache.dat")
	if err != nil {
		t.Skipf("no rAthena tree: %v", err)
	}
	if c.Len() == 0 {
		t.Fatal("cache is empty")
	}
	var name string
	for _, n := range c.Names() {
		if n == "prontera" {
			name = n
			break
		}
	}
	if name == "" {
		t.Skip("cache has no prontera map")
	}
	m, err := c.Load(name)
	if err != nil {
		t.Fatalf("Load(%s): %v", name, err)
	}
	if m.Xs != 300 || m.Ys != 300 {
		t.Logf("prontera is %dx%d", m.Xs, m.Ys)
	}
	walkable := 0
	for _, cell := range m.Cells {
		if cell.Walkable() {
			walkable++
		}
	}
	if walkable == 0 || walkable == len(m.Cells) {
		t.Fatalf("implausible walkable share: %d/%d", walkable, len(m.Cells))
	}
}
