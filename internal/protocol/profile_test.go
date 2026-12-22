package protocol

import (
	"encoding/binary"
	"testing"
)

func TestProfileRemapsInboundAndOutboundOpcodes(t *testing.T) {
	t.Cleanup(func() { SetActiveProfile(nil) })

	const yamlCfg = `
packet_version: 20211103
inherit_default: true
opcodes:
  CZ_ENTER: 0x0436
  CZ_TICK_SEND: 0x0360
  HC_ACK_CHARINFO_PER_PAGE: 0x099D
  ZC_NOTIFY_TIME: 0x0080
`
	p, err := ParseProfile([]byte(yamlCfg))
	if err != nil {
		t.Fatalf("ParseProfile: %v", err)
	}
	SetActiveProfile(p)

	if got := ActivePacketVersion(); got != 20211103 {
		t.Fatalf("ActivePacketVersion() = %d, want 20211103", got)
	}

	// Inbound wire opcode 0x0436 (19 bytes) decodes to canonical CZ_ENTER (0x0888).
	dec := DecoderFor(TableMap)
	raw := make([]byte, 19)
	binary.LittleEndian.PutUint16(raw, 0x0436)
	frame, rest, err := dec.ReadFrame(raw)
	if err != nil {
		t.Fatalf("ReadFrame(0x0436): %v", err)
	}
	if len(rest) != 0 || frame.Opcode != HeaderCZEnter {
		t.Fatalf("frame = (0x%04X, rest=%d), want (0x%04X, rest=0)", frame.Opcode, len(rest), HeaderCZEnter)
	}

	// Outbound encoder emits remapped wire opcode 0x099D instead of 0x0B72.
	encoded, err := (HCAckCharInfoPerPage{}).Encode()
	if err != nil {
		t.Fatalf("HCAckCharInfoPerPage.Encode: %v", err)
	}
	if got := binary.LittleEndian.Uint16(encoded); got != 0x099D {
		t.Fatalf("HCAckCharInfoPerPage wire opcode = 0x%04X, want 0x099D", got)
	}

	// EncodeFrame also resolves remapped outbound opcodes.
	frameBytes, err := EncodeFrame(HeaderZCNotifyTime, make([]byte, 4))
	if err != nil {
		t.Fatalf("EncodeFrame(ZC_NOTIFY_TIME): %v", err)
	}
	if got := binary.LittleEndian.Uint16(frameBytes); got != 0x0080 {
		t.Fatalf("EncodeFrame wire opcode = 0x%04X, want 0x0080", got)
	}
}

func TestProfileRejectsInvalidYAML(t *testing.T) {
	if _, err := ParseProfile([]byte("opcodes:\n  CZ_ENTER: 0x0436\n")); err == nil {
		t.Fatal("expected error when packet_version is missing")
	}
	if _, err := ParseProfile([]byte("packet_version: 20211103\nopcodes:\n  NO_SUCH_OP: 0x1234\n")); err == nil {
		t.Fatal("expected error for unknown canonical opcode name")
	}
}

func TestLoadGeneratedProfiles(t *testing.T) {
	for _, tc := range []struct {
		path    string
		version int
		enter   uint16
	}{
		{"../../config/opcodes/20250604.yml", 20250604, 0x0888},
		{"../../config/opcodes/20121212.yml", 20121212, 0x0363},
	} {
		p, err := LoadProfileFile(tc.path)
		if err != nil {
			t.Fatalf("LoadProfileFile(%s): %v", tc.path, err)
		}
		if p.PacketVersion != tc.version {
			t.Fatalf("%s version = %d, want %d", tc.path, p.PacketVersion, tc.version)
		}
		if got := p.InCanonical(TableMap, tc.enter); got != HeaderCZEnter {
			t.Fatalf("%s InCanonical(0x%04X) = 0x%04X, want 0x%04X", tc.path, tc.enter, got, HeaderCZEnter)
		}
	}
}
