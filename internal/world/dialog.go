package world

import (
	"github.com/bouroo/goAthena/internal/data"
	"github.com/bouroo/goAthena/internal/persistence"
	"github.com/bouroo/goAthena/internal/protocol"
)

// This file is M8's dialog state machine, its kafra window and its warp.
//
// The fork keeps one open script per player: `sd->npc_id` (npc_scriptcont,
// src/map/npc.cpp:2292) is set while a dialog runs and cleared when the script
// ends, which is why one conversation per player is enough state. The
// statements themselves are already compiled (npc.go); this is the runner.

// Dialog states. `wait` is the fork's script STOP state with the next button
// up, `menu` and `input` are its RERUNLINE states
// (clif_parse_NpcSelectMenu / clif_parse_NpcAmountInput re-run the statement).
type dialogState uint8

const (
	dialogIdle dialogState = iota
	dialogNext
	dialogMenu
	dialogInput
)

// dialog is one player's open NPC conversation. Only the player entity owns
// one, and only while it runs.
type dialog struct {
	npcID uint32
	// pc is the statement index that runs at the end of a statement,
	// i.e. the next one.
	pc int
	// ready is the statement waiting for the client: the one whose answer
	// re-runs it (select/input) or which merely pumps the next one.
	state dialogState
	// text is the accumulated mes buffer of the current block. The fork
	// keeps it in the client; v1 keeps it here so the e2e can print the
	// dialog verbatim.
	text string
	// vars is the script's `@variable` table. The subset has one variable
	// form (`@n`), but the map is what the fork's pc_setreg gives.
	vars map[string]int32
	// kafra marks that this dialog has the storage window open, so a
	// CZ_CLOSE_STORE closes it without ending the script.
	kafra bool
	// inputVar is the variable an `input` statement is filling.
	inputVar string
}

// interaction state lives on the player entity; it is touched only on the
// shard goroutine.

// Talk is CZ_CONTACTNPC: the player clicked the NPC with this object id.
//
// clif_parse_NpcClicked (src/map/clif.cpp:12220) refuses the click when the
// player cannot act or already has a dialog open, then npc_click runs the
// script. The distance test is npc_checknear's AREA_SIZE+1 square
// (src/map/npc.cpp:2143).
func (s *Shard) Talk(accountID, npcID uint32) {
	s.Call(func() {
		p, ok := s.ents[accountID]
		if !ok || !p.isPlayer() || p.dead {
			return
		}
		if p.dlg != nil {
			return
		}
		n, ok := s.ents[npcID]
		if !ok || n.kind != kindNpc || n.npc == nil || n.m != p.m {
			return
		}
		if maxAxis(int(p.x)-int(n.x), int(p.y)-int(n.y)) > AreaSize+1 {
			return
		}
		p.dlg = &dialog{npcID: n.id, vars: make(map[string]int32)}
		s.runDialog(p, n)
	})
}

// CloseDialog is CZ_CLOSE_DIALOG: the player pressed the close button, or the
// client closed the window. npc_scriptcont(closing=true) ends the script, and
// clif_scriptclose has already told the client to close it.
func (s *Shard) CloseDialog(accountID, npcID uint32) {
	s.Call(func() {
		p, ok := s.ents[accountID]
		if !ok || !p.isPlayer() || p.dlg == nil || p.dlg.npcID != npcID {
			return
		}
		s.endDialog(p)
	})
}

// NextDialog is CZ_NEXT_DIALOG: the player pressed next, which resumes a script
// stopped on `next`.
func (s *Shard) NextDialog(accountID, npcID uint32) {
	s.Call(func() {
		p, ok := s.ents[accountID]
		if !ok || !p.isPlayer() || p.dlg == nil || p.dlg.npcID != npcID || p.dlg.state != dialogNext {
			return
		}
		if n, ok := s.ents[npcID]; ok {
			s.runDialog(p, n)
		}
	})
}

// SelectMenu is CZ_SELECT_MENU: the player picked entry `choice`. The wire's
// choice is 1-based with 0xFF for cancel (clif_parse_NpcSelectMenu,
// src/map/clif.cpp:13339), and buildin_select stores the same 1-based number in
// `@menu` (script.cpp:5270-5290).
func (s *Shard) SelectMenu(accountID, npcID uint32, choice uint8) {
	s.Call(func() {
		p, ok := s.ents[accountID]
		if !ok || !p.isPlayer() || p.dlg == nil || p.dlg.npcID != npcID || p.dlg.state != dialogMenu {
			return
		}
		n, ok := s.ents[npcID]
		if !ok || n.kind != kindNpc || n.npc == nil {
			return
		}
		if choice == 0xFF || choice == 0 {
			s.endDialog(p)
			return
		}
		if int(choice) > len(menuEntries(p.dlg.dlgText(n))) {
			// The fork kicks a client that answers outside the menu it was
			// given (clif_parse_NpcSelectMenu's range check).
			s.endDialog(p)
			return
		}
		p.dlg.vars["@menu"] = int32(choice)
		// The fork re-runs the statement line (RERUNLINE) and reads the
		// answer; v1 stores the answer and steps past it.
		p.dlg.pc++
		p.dlg.state = dialogIdle
		s.runDialog(p, n)
	})
}

// InputValue is CZ_INPUT_EDITDLG: the player typed a number into `input @n`.
func (s *Shard) InputValue(accountID, npcID uint32, value int32) {
	s.Call(func() {
		p, ok := s.ents[accountID]
		if !ok || !p.isPlayer() || p.dlg == nil || p.dlg.npcID != npcID || p.dlg.state != dialogInput {
			return
		}
		n, ok := s.ents[npcID]
		if !ok || n.kind != kindNpc || n.npc == nil {
			return
		}
		if p.dlg.inputVar != "" {
			p.dlg.vars[p.dlg.inputVar] = value
		}
		p.dlg.pc++
		p.dlg.state = dialogIdle
		s.runDialog(p, n)
	})
}

// dlgText is the menu text of the statement the dialog is stopped on.
func (d *dialog) dlgText(n *entity) string {
	if n.npc == nil || d.pc < 0 || d.pc >= len(n.npc.Script.Stmts) {
		return ""
	}
	return n.npc.Script.Stmts[d.pc].Text
}

// runDialog executes statements until one blocks on the client or the script
// ends.
func (s *Shard) runDialog(p, n *entity) {
	d := p.dlg
	if d == nil || n.npc == nil {
		s.endDialog(p)
		return
	}
	for d.pc < len(n.npc.Script.Stmts) {
		if !s.stepDialog(p, n) {
			return
		}
	}
	s.endDialog(p)
}

// stepDialog runs one statement and reports whether the script may continue.
// The statements that wait on the client (next, select, input, storage) stop it
// and leave pc on the blocking statement, which is the fork's STOP/RERUNLINE
// split.
func (s *Shard) stepDialog(p, n *entity) bool {
	d := p.dlg
	st := n.npc.Script.Stmts[d.pc]
	switch st.Op {
	case opMes:
		// clif_scriptmes appends to the window; v1 sends each line as its
		// own packet, with the literal bytes (docs/handoff.md §6 records
		// the `\n` and colour handling the fork does and v1 does not).
		d.text += st.Text
		s.sendEncoded(p, protocol.ZCSayDialog{NPCID: n.id, Message: st.Text})
		d.pc++
	case opNext:
		s.sendEncoded(p, protocol.ZCDialogButton{Header: protocol.HeaderZCWaitDialog, NPCID: n.id})
		d.state = dialogNext
		d.pc++
		return false
	case opSelect:
		s.sendEncoded(p, protocol.ZCMenuList{NPCID: n.id, Menu: st.Text})
		d.state = dialogMenu
		return false
	case opInput:
		s.sendEncoded(p, protocol.ZCDialogButton{Header: protocol.HeaderZCOpenEditDlg, NPCID: n.id})
		d.state = dialogInput
		d.inputVar = st.Var
		return false
	case opClose:
		s.sendEncoded(p, protocol.ZCDialogButton{Header: protocol.HeaderZCCloseDialog, NPCID: n.id})
		d.state = dialogIdle
		d.pc++
		s.endDialog(p)
		return false
	case opStorage:
		s.openStorage(p)
		d.kafra = true
		d.pc++
		// The window stays open for its own packets, so the script blocks
		// here without a dialog button.
		return false
	case opWarp:
		if !s.served[st.Text] {
			// The warp leaves this shard: the redirect owns the connection
			// from here, and the script ends with the player's presence on
			// this map. A close button on top of the redirect would be a
			// packet for a client that is already dialling the other shard.
			if s.handoffWarp(p, st.Text, st.X, st.Y) {
				s.endDialog(p)
				return false
			}
			d.pc++
			return true
		}
		s.warp(p, st.Text, st.X, st.Y)
		d.pc++
	default:
		return false
	}
	return true
}

// endDialog drops the conversation. The fork's npc_scriptend clears
// sd->npc_id and, when the storage is open, closes it (npc_scriptcont's CLOSE
// state runs the script out first, which is what clif_storageclose answers);
// v1 sends the same ZC_CLOSE_STORE so the window does not outlive the script.
func (s *Shard) endDialog(p *entity) {
	if p.dlg == nil {
		return
	}
	if p.dlg.kafra {
		if pkt, err := (protocol.ZCCloseStore{}).Encode(); err == nil {
			s.sendTo(p, pkt)
		}
	}
	p.dlg = nil
}

// menuEntries splits a select's wire text into its entries, the way
// menu_countoptions counts them: an empty entry between two colons still counts
// (script.cpp:5061-5077).
func menuEntries(text string) []string {
	var out []string
	start := 0
	for i := 0; i < len(text); i++ {
		if text[i] == ':' {
			out = append(out, text[start:i])
			start = i + 1
		}
	}
	return append(out, text[start:])
}

// Warp is a script-issued `warp "map",x,y`. A map this shard serves moves the
// player in place (pc_setpos with a local mapindex); a map it does not serve is
// handed to the shard the zone directory names for it (ZC_NPCACK_SERVERMOVE),
// which is the M9 redirect.
func (s *Shard) Warp(accountID uint32, mapName string, x, y uint16) (ok bool) {
	s.Call(func() {
		p, found := s.ents[accountID]
		if !found || !p.isPlayer() || p.dead {
			return
		}
		ok = s.warp(p, mapName, x, y)
	})
	return ok
}

// warp moves a player to a cell of a map this shard serves, or hands it to the
// shard that serves a map this one does not.
//
// The order is clif_changemap then clif_spawn (pc_setpos -> unit_movepos):
// ZC_NPCACK_MAPMOVE tells the client where it stands, then the stand entry and
// the area's entries make it visible again. A cross-shard warp replaces the
// first packet with ZC_NPCACK_SERVERMOVE and leaves the reconnect to the client.
func (s *Shard) warp(p *entity, mapName string, x, y uint16) bool {
	if !s.served[mapName] {
		return s.handoffWarp(p, mapName, x, y)
	}
	if x == 0 && y == 0 {
		return false
	}
	if !s.walkable(mapName, int(x), int(y)) {
		return false
	}
	s.leaveArea(p)
	if pkt, err := (protocol.ZCNpcAckMapMove{MapName: gatName(mapName), X: x, Y: y}).Encode(); err == nil {
		s.sendTo(p, pkt)
	}
	p.x, p.y = x, y
	p.m = s.mapFor(mapName)
	p.walkPath = nil
	p.known = make(map[uint32]bool)
	buildEntry(p)
	s.add(p)
	s.sendTo(p, p.entry)
	s.announce(p)
	s.showAreaTo(p)
	return true
}

// leaveArea tells everyone who could see p that it is gone, which is what
// clif_clearunit_area(AREA_WOS) does before a map change.
func (s *Shard) leaveArea(p *entity) {
	s.despawn(p, vanishOutOfSight)
}

// openStorage sends the kafra window: the storage list, framed by
// ZC_INVENTORY_START / ZC_INVENTORY_END, then the slot count
// (storage_storageopen -> clif_storagelist + clif_updatestorageamount,
// src/map/storage.cpp:139-150).
//
// The window is sent even though M7 never sent an inventory list: the client
// draws both panes from the same burst, and a storage window without its own
// list shows an empty kafra, not a broken one. See docs/handoff.md §6.
func (s *Shard) openStorage(p *entity) {
	rows := s.storageRows(p.id)
	var normal, equip []protocol.StorageItem
	for i, row := range rows {
		it := s.storageItem(row, uint16(i+1)) //nolint:gosec // bounded by storageRows
		if it.Equippable {
			equip = append(equip, it)
		} else {
			normal = append(normal, it)
		}
	}
	// The name is the fork's storage_getName(0) default.
	s.sendEncoded(p, protocol.ZCInventoryStart{InvType: protocol.InvTypeStorage, Name: "Storage"})
	if len(normal) > 0 {
		s.sendEncoded(p, protocol.ZCStoreItemListNormal{InvType: protocol.InvTypeStorage, Items: normal})
	}
	if len(equip) > 0 {
		s.sendEncoded(p, protocol.ZCStoreItemListEquip{InvType: protocol.InvTypeStorage, Items: equip})
	}
	s.sendEncoded(p, protocol.ZCInventoryEnd{InvType: protocol.InvTypeStorage})
	s.sendEncoded(p, protocol.ZCStoreItemCount{
		Amount: uint16(len(rows)), //nolint:gosec // bounded by the storage cap
		Max:    maxStorage,
	})
}

// maxStorage is MIN_STORAGE = MAX_STORAGE 600 when the VIP system is off
// (src/config/core.hpp:68, src/common/mmo.hpp:97): v1 has no VIP lane.
const maxStorage uint16 = 600

// storageRows is the stored rows of one account, kept on the player entity so
// the window does not read the database on every open. The map role fills it
// on entry and every move writes through.
func (s *Shard) storageRows(accountID uint32) []persistence.Item {
	if p, ok := s.ents[accountID]; ok && p.isPlayer() {
		return p.storage
	}
	return nil
}

// storageItem turns a stored row into its wire row. Equippable items take the
// EQUIPITEM_INFO shape (itemdb_isstackable2's inverse), everything else the
// NORMALITEM_INFO shape.
func (s *Shard) storageItem(row persistence.Item, clientIndex uint16) protocol.StorageItem {
	it := protocol.StorageItem{
		Index:      clientIndex,
		ItemID:     row.NameID,
		Amount:     row.Amount,
		Identified: boolBit(row.Identify != 0),
		Damaged:    row.Attribute,
		Location:   row.Equip,
		Refine:     row.Refine,
	}
	if item, ok := s.item(row.NameID); ok {
		it.Type = uint8(itemTypeOf(string(item.Type))) //nolint:gosec // itemtype() fits a byte
		it.Equippable = item.Type == data.ItemTypeWeapon || item.Type == data.ItemTypeArmor
	}
	return it
}

// sendEncoded encodes one packet and queues it, logging an encode failure: a
// packet whose layout the protocol package fixes cannot fail, so a failure is a
// programming error the protocol tests catch.
func (s *Shard) sendEncoded(e *entity, pkt interface{ Encode() ([]byte, error) }) {
	b, err := pkt.Encode()
	if err != nil {
		s.logger().Error("world: encode packet", "entity", e.id, "err", err)
		return
	}
	s.sendTo(e, b)
}

// boolBit renders a boolean as the wire's 0/1 byte.
func boolBit(v bool) uint8 {
	if v {
		return 1
	}
	return 0
}

// HasDialog reports whether a player has an NPC conversation open, which is
// pc_cant_act's `sd->npc_id` (src/map/pc.hpp:1173).
func (s *Shard) HasDialog(accountID uint32) (open bool) {
	s.Call(func() {
		if p, ok := s.ents[accountID]; ok && p.isPlayer() {
			open = p.dlg != nil
		}
	})
	return open
}
