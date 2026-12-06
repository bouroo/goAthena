package world

import (
	"github.com/bouroo/goAthena/internal/data"
	"github.com/bouroo/goAthena/internal/persistence"
	"github.com/bouroo/goAthena/internal/protocol"
)

// This file is M7's item half: what an equipped set contributes to the status
// matrix, the status window packet, and the three client requests (use, equip,
// unequip) with the fork's validation and answers.
//
// The fork's default build is RENEWAL, so every derivation below takes the
// `#ifndef RENEWAL` / `#else` branch and says so.

// Equip-slot bits this tree names, from src/common/mmo.hpp:336-362.
const (
	eqpHandR uint32 = 0x000002 // EQP_HAND_R, EQP_WEAPON
)

// fistASPD is job_aspd.yml's Novice fist, the fallback when the job table is
// not loaded.
const fistASPD int32 = 500

// loadout is what the equipped rows add to a player's status matrix, in the
// terms status_calc_pc fills from the equipment loop (src/map/status.cpp:3925):
// the right hand's weapon attack and level, its attack range and weapon type,
// and the armour's hard DEF.
type loadout struct {
	weaponAtk   int32
	weaponLevel int32
	weaponRange int32
	// weaponType is job_aspd.yml's BaseASPD key: "Fist" with no weapon.
	weaponType string
	// aspdBase is that key's delay for the character's job, filled by the
	// shard because the job table lives there.
	aspdBase int32
	def      int32
}

// baseASPD is the weapon's base delay, the fist's when the job table has no
// entry.
func (l loadout) baseASPD() int32 {
	if l.aspdBase <= 0 {
		return fistASPD
	}
	return l.aspdBase
}

// loadoutOf folds the equipped rows into a loadout. A row whose item the
// database does not know contributes nothing, the way itemdb's missing row
// leaves status_calc_pc's equipment loop early.
func loadoutOf(rows []persistence.Item, items *data.Items) loadout {
	l := loadout{weaponType: "Fist", weaponRange: 1}
	if items == nil {
		return l
	}
	for _, row := range rows {
		if row.Equip == 0 {
			continue
		}
		item, ok := items.Get(row.NameID)
		if !ok {
			continue
		}
		switch item.Type {
		case data.ItemTypeArmor:
			// base_status->def += inventory_data[index]->def
			// (src/map/status.cpp:3931).
			l.def += int32(item.Defense) //nolint:gosec // item_db defence
		case data.ItemTypeWeapon:
			if row.Equip&eqpHandR == 0 {
				continue
			}
			l.weaponAtk = int32(item.Attack) //nolint:gosec // item_db attack
			l.weaponLevel = int32(item.WeaponLevel)
			l.weaponType = item.WeaponType()
			l.weaponRange = int32(maxInt(item.Range, 1)) //nolint:gosec // item_db range
		}
	}
	return l
}

// maxParameter is battle_config.max_parameter, conf/battle/player.conf:114.
const maxParameter = 99

// needStatusPoint is pc_need_status_point(sd, type, 1) (src/map/pc.cpp:8878):
// the cost of one point at the stored value, zero once the stat is at
// pc_maxparameter. The cost itself is PC_STATUS_POINT_COST's pre-renewal arm,
// `1 + (low+9)/10` (src/map/pc.cpp:8872).
func needStatusPoint(stat int32) uint8 {
	if stat >= maxParameter {
		return 0
	}
	cost := 1 + (stat+9)/10
	if cost < 0 {
		cost = 0
	}
	return uint8(cost) //nolint:gosec // bounded by the division above
}

// matkPair is status_base_matk_min/max's pre-renewal arm (src/map/status.cpp:
// 2511-2516): int + (int/7)^2 and int + (int/5)^2.
func matkPair(intel int32) (minMatk, maxMatk int16) {
	return int16(intel + (intel/7)*(intel/7)), int16(intel + (intel/5)*(intel/5)) //nolint:gosec // capped by the stat range
}

// statusPacket builds ZC_STATUS from the computed matrix, which is what
// clif_initialstatus sends (src/map/clif.cpp:4120-4165). Every derived field
// takes the non-renewal macro from src/map/pc.hpp:1260-1280:
//
//	attPower    = batk + rhw.atk + lhw.atk   (pc_leftside_atk)
//	refining    = rhw.atk2 + lhw.atk2        (pc_rightside_atk)
//	max/min matk= matk_max / matk_min        (pc_rightside/leftside_matk)
//	itemdef     = def                        (pc_leftside_def)
//	plusdef     = def2                       (pc_rightside_def)
//	mdef        = mdef                       (pc_leftside_mdef, 0 without gear)
//	plusmdef    = mdef2 - vit/2              (pc_rightside_mdef, ≥ 0)
//	hit, flee    = battle_status.hit/flee
//	plusflee    = flee2/10, crit = cri/10
//	ASPD        = battle_status.amotion, plusASPD = 0
//
// mdef2 is status_calc_misc's pre-renewal `int + vit/2` (status.cpp:2710), so
// plusmdef reduces to INT.
func statusPacket(ch persistence.Character, s stats) protocol.ZCStatus {
	minMatk, maxMatk := matkPair(s.intel)
	mdef2 := s.intel + s.vit/2
	plusMDef := mdef2 - s.vit/2
	if plusMDef < 0 {
		plusMDef = 0
	}
	return protocol.ZCStatus{
		Point: uint16(ch.StatusPoint), //nolint:gosec // the packet field is u16
		Stats: [6]uint8{
			clampStat(s.str), clampStat(s.agi), clampStat(s.vit),
			clampStat(s.intel), clampStat(s.dex), clampStat(s.luk),
		},
		Need: [6]uint8{
			needStatusPoint(s.str), needStatusPoint(s.agi), needStatusPoint(s.vit),
			needStatusPoint(s.intel), needStatusPoint(s.dex), needStatusPoint(s.luk),
		},
		Attack:   int16(s.batk + s.atkMax), //nolint:gosec // capped by the stat range
		Refining: 0,                        // rhw.atk2 is the refine bonus: no refine in v1
		MaxMatk:  maxMatk,
		MinMatk:  minMatk,
		ItemDef:  int16(s.def1), //nolint:gosec // capped by the armour table
		PlusDef:  int16(s.def2), //nolint:gosec // VIT
		MDef:     0,
		PlusMDef: int16(plusMDef),     //nolint:gosec // bounded by the stat range
		Hit:      int16(s.hit),        //nolint:gosec // min32 clamps to MaxInt16
		Flee:     int16(s.flee),       //nolint:gosec // same
		PlusFlee: int16(s.flee2 / 10), //nolint:gosec // capped by the stat range
		Crit:     int16(s.cri / 10),   //nolint:gosec // same
		ASPD:     int16(s.amotion),    //nolint:gosec // capped by MIN_ASPD
		PlusASPD: 0,
	}
}

// clampStat is `min(sd.status.str, UINT8_MAX)` from clif_initialstatus.
func clampStat(v int32) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

// UseItem is CZ_USE_ITEM: index is the server-side inventory slot
// (`n = RFIFOW(...)-2`, src/map/clif.cpp:12114).
//
// The v1 ceiling is itemheal, which pc_useitem runs through the script engine
// (src/map/script.cpp:6038): `itemheal <hp>,<sp>`. The heal is not the raw
// roll; pc_itemheal multiplies it by `100 + vit*2` over 100 (hp) and
// `100 + int*2` over 100 (sp) with no skills (src/map/pc.cpp:10796-10828).
// Anything the parser refuses is an unusable item: the fork answers result 0 so
// the client does not hang (clif_parse_UseItem, src/map/clif.cpp:12127).
//
// save applies the row's new amount, or deletes the row at zero; it runs before
// anything is acknowledged, so a database failure leaves the item untouched.
func (s *Shard) UseItem(accountID uint32, index int, save func(row persistence.Item, amount uint16, remove bool) error) {
	s.Post(func() {
		e, ok := s.ents[accountID]
		if !ok || !e.isPlayer() || e.dead {
			return
		}
		if index < 0 || index >= len(e.inv) {
			return
		}
		row := e.inv[index]
		item, known := s.item(row.NameID)
		if !known || row.Amount == 0 || item.Type != data.ItemTypeHealing {
			s.useItemAck(e, index, row, row.Amount, false)
			return
		}
		heal, ok := data.ParseHeal(item.Script)
		if !ok {
			s.useItemAck(e, index, row, row.Amount, false)
			return
		}

		hp := int32(heal.HP.Roll(s.rngInt)) //nolint:gosec // item_db script values
		sp := int32(heal.SP.Roll(s.rngInt)) //nolint:gosec // same
		hp = healWithBonus(hp, 100+e.stats.vit*2)
		sp = healWithBonus(sp, 100+e.stats.intel*2)

		amount := row.Amount - 1
		remove := amount == 0
		if err := save(row, amount, remove); err != nil {
			s.logger().Error("world: consume item", "item", row.NameID, "err", err)
			s.useItemAck(e, index, row, row.Amount, false)
			return
		}
		// pc_delitem's order: the ack carries the remaining amount (0 when
		// the stack is gone) and is sent before the heal (pc_useitem,
		// src/map/pc.cpp:6584-6588).
		s.useItemAck(e, index, row, amount, true)
		if remove {
			e.inv = append(e.inv[:index], e.inv[index+1:]...)
		} else {
			e.inv[index].Amount = amount
		}

		// status_heal caps at max_hp - hp and pc_heal(type 1) answers with
		// clif_updatestatus(SP_HP), a ZC_PAR_CHANGE (src/map/pc.cpp:10764).
		if hp > 0 {
			s.healHP(e, hp)
			s.sendParChange(e, protocol.SPHP, e.hp)
		}
		if sp > 0 {
			s.healSP(e, sp)
			s.sendParChange(e, protocol.SPSP, e.sp)
		}
		// pc_delitem's weight update: SP_WEIGHT rides ZC_PAR_CHANGE.
		s.sendParChange(e, protocol.SPWeight, s.weightOf(e.inv))
	})
}

// sendParChange sends one ZC_PAR_CHANGE, which is how clif_updatestatus
// reports every 32-bit status value.
func (s *Shard) sendParChange(e *entity, variable uint16, value int32) {
	pkt, err := protocol.ZCParChange{Var: variable, Value: value}.Encode()
	if err != nil {
		s.logger().Error("world: encode par change", "var", variable, "err", err)
		return
	}
	s.sendTo(e, pkt)
}

// healWithBonus is pc_itemheal's `tmp = hp * bonus / 100` with the fork's
// "only replace when it grew" guard (src/map/pc.cpp:10814-10815).
func healWithBonus(amount, bonus int32) int32 {
	if amount <= 0 {
		return 0
	}
	tmp := amount * bonus / 100
	if bonus != 100 && tmp > amount {
		return tmp
	}
	return amount
}

// useItemAck answers with ZC_USE_ITEM_ACK2. The index is the client slot
// (server index + 2, clif_useitemack's `index + 2`).
func (s *Shard) useItemAck(e *entity, index int, row persistence.Item, amount uint16, ok bool) {
	result := uint8(0)
	if ok {
		result = 1
	}
	pkt, err := protocol.ZCUseItemAck{
		Index: uint16(index + 2), ItemID: row.NameID, AID: e.id, Amount: amount, Result: result, //nolint:gosec // inventory is bounded
	}.Encode()
	if err != nil {
		s.logger().Error("world: encode use-item ack", "err", err)
		return
	}
	s.sendTo(e, pkt)
}

// Equip is CZ_REQ_WEAR_EQUIP: index is the server-side inventory slot and
// position the requested EQP_* mask.
//
// The checks are pc_isequip and pc_equipitem's (src/map/pc.cpp:1855-1974,
// :12116-12300), in the fork's order:
//
//	unknown item or no equip location   -> fail
//	equip level above the base level    -> ITEM_EQUIP_ACK_FAILLEVEL
//	position & ~item->equip != 0        -> fail
//	position already occupied           -> unequip the occupant first
//
// This PACKETVER's flag enum is OK 0, FAILLEVEL 1, FAIL 2 (clif.hpp:525-532),
// which is the inverse of the classic values.
func (s *Shard) Equip(accountID uint32, index int, position uint32, save func(row persistence.Item, equip uint32) error) {
	s.Post(func() {
		e, ok := s.ents[accountID]
		if !ok || !e.isPlayer() || e.dead || index < 0 || index >= len(e.inv) {
			return
		}
		row := e.inv[index]
		item, known := s.item(row.NameID)
		if !known {
			s.equipAck(e, index, 0, 0, protocol.EquipAckFail)
			return
		}
		pos, result := equipCheck(item, row, e.char.BaseLevel, position)
		if result != protocol.EquipAckOK {
			s.equipAck(e, index, 0, 0, result)
			return
		}
		// A taken slot is freed first (pc_equipitem's equip_index loop),
		// which answers the occupant's own unequip ack.
		for i := range e.inv {
			if i == index || e.inv[i].Equip == 0 || e.inv[i].Equip&pos == 0 {
				continue
			}
			prev := e.inv[i].Equip
			if err := save(e.inv[i], 0); err != nil {
				s.logger().Error("world: unequip occupant", "item", e.inv[i].NameID, "err", err)
				s.equipAck(e, index, 0, 0, protocol.EquipAckFail)
				return
			}
			e.inv[i].Equip = 0
			s.sendTakeoffAck(e, i, prev, false)
		}
		if err := save(row, pos); err != nil {
			s.logger().Error("world: equip", "item", row.NameID, "err", err)
			s.equipAck(e, index, 0, 0, protocol.EquipAckFail)
			return
		}
		e.inv[index].Equip = pos
		s.refreshStats(e)
		// wItemSpriteNumber is the item's View, and only a visible slot
		// carries one (clif_equipitemack's EQP_VISIBLE arm).
		var sprite uint16
		if pos&eqpHandR != 0 {
			sprite = item.View
		}
		s.equipAck(e, index, pos, sprite, protocol.EquipAckOK)
		s.sendStatus(e)
	})
}

// equipCheck is pc_isequip plus pc_equipitem's slot test (src/map/pc.cpp:
// 1855-1974, :12116-12300): it returns the mask the item would occupy and this
// PACKETVER's result byte (OK 0, FAILLEVEL 1, FAIL 2, clif.hpp:525-532).
func equipCheck(item data.Item, row persistence.Item, baseLevel uint16, position uint32) (uint32, uint8) {
	allowed := item.EquipMask()
	switch {
	case allowed == 0 || row.Identify == 0:
		return 0, protocol.EquipAckFail
	case item.EquipLevelMin > 0 && uint32(item.EquipLevelMin) > uint32(baseLevel): //nolint:gosec // both non-negative table values
		return 0, protocol.EquipAckLowLevel
	}
	pos := allowed & position
	if pos == 0 || row.Equip != 0 {
		return 0, protocol.EquipAckFail
	}
	return pos, protocol.EquipAckOK
}

// Unequip is CZ_REQ_TAKEOFF_EQUIP. The request names the client slot only
// (clif_parse_UnequipItem, src/map/clif.cpp:12186); an item that is not worn is
// refused, and the ack's flag is inverted (clif.cpp:4343).
func (s *Shard) Unequip(accountID uint32, index int, save func(row persistence.Item, equip uint32) error) {
	s.Post(func() {
		e, ok := s.ents[accountID]
		if !ok || !e.isPlayer() || e.dead {
			return
		}
		if index < 0 || index >= len(e.inv) {
			return
		}
		row := e.inv[index]
		pos := row.Equip
		if pos == 0 {
			s.sendTakeoffAck(e, index, 0, true)
			return
		}
		if err := save(row, 0); err != nil {
			s.logger().Error("world: unequip", "item", row.NameID, "err", err)
			s.sendTakeoffAck(e, index, pos, true)
			return
		}
		e.inv[index].Equip = 0
		s.refreshStats(e)
		s.sendTakeoffAck(e, index, pos, false)
		s.sendStatus(e)
	})
}

// refreshStats recomputes a player's matrix after an equipment change. The
// attack delay follows the weapon (status_base_amotion_pc's
// `#ifndef RENEWAL_ASPD` arm, src/map/status.cpp:2402-2411).
func (s *Shard) refreshStats(e *entity) {
	e.loadout = loadoutOf(e.inv, s.items)
	e.loadout.aspdBase = s.baseASPD(e.char.Class, e.loadout.weaponType)
	e.stats = playerStats(&e.char, e.loadout)
	e.stats.player = true
	e.atkDelay = playerAttackDelay(e.stats.agi, e.stats.dex, e.loadout.baseASPD())
}

// baseASPD is the job's attack delay for a weapon type, from job_aspd.yml,
// 500 ms when the table is not loaded.
func (s *Shard) baseASPD(class uint16, weapon string) int32 {
	if s.jobs == nil {
		return fistASPD
	}
	return int32(s.jobs.BaseASPD(data.JobName(class), weapon)) //nolint:gosec // a YAML delay
}

// item resolves an item id against the loaded database.
func (s *Shard) item(id uint32) (data.Item, bool) {
	if s.items == nil {
		return data.Item{}, false
	}
	return s.items.Get(id)
}

// weightOf is status_calc_weight's inventory sum (src/map/status.cpp:3665).
func (s *Shard) weightOf(rows []persistence.Item) int32 {
	var weight int32
	for _, row := range rows {
		item, ok := s.item(row.NameID)
		if !ok {
			continue
		}
		weight += int32(item.Weight) * int32(row.Amount) //nolint:gosec // both bounded by the schema
	}
	return weight
}

// healHP adds hp to the player, capped at max HP (status_heal,
// src/map/status.cpp:1834).
func (s *Shard) healHP(e *entity, hp int32) {
	room := int32(e.char.MaxHP) - e.hp //nolint:gosec // the schema is uint32
	if hp > room {
		hp = room
	}
	if hp > 0 {
		e.hp += hp
	}
}

// healSP is the same for SP.
func (s *Shard) healSP(e *entity, sp int32) {
	room := int32(e.char.MaxSP) - e.sp //nolint:gosec // the schema is uint32
	if sp > room {
		sp = room
	}
	if sp > 0 {
		e.sp += sp
	}
}

// equipAck answers an equip request with ZC_REQ_WEAR_EQUIP_ACK. index is the
// server slot; clif_equipitemack writes `index + 2` itself.
func (s *Shard) equipAck(e *entity, index int, location uint32, sprite uint16, result uint8) {
	pkt, err := protocol.ZCReqWearEquipAck{
		Index: uint16(index + 2), Location: location, Sprite: sprite, Result: result, //nolint:gosec // inventory is bounded
	}.Encode()
	if err != nil {
		s.logger().Error("world: encode equip ack", "err", err)
		return
	}
	s.sendTo(e, pkt)
}

// sendTakeoffAck answers an unequip request; failed is the server's success
// inverted, which is what the packet carries at this PACKETVER.
func (s *Shard) sendTakeoffAck(e *entity, index int, location uint32, failed bool) {
	pkt, err := protocol.ZCReqTakeoffEquipAck{
		Index: uint16(index + 2), Location: location, Failed: failed, //nolint:gosec // inventory is bounded
	}.Encode()
	if err != nil {
		s.logger().Error("world: encode unequip ack", "err", err)
		return
	}
	s.sendTo(e, pkt)
}

// sendStatus re-sends the computed status window after an equipment change,
// which is the ZC_STATUS clif_initialstatus would send.
func (s *Shard) sendStatus(e *entity) {
	raw, err := statusPacket(e.char, e.stats).Encode()
	if err != nil {
		s.logger().Error("world: encode status", "err", err)
		return
	}
	s.sendTo(e, raw)
}
