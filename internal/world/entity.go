package world

import (
	"github.com/bouroo/goAthena/internal/persistence"
	"github.com/bouroo/goAthena/internal/protocol"
)

// kind is what an entity is: rAthena's BL_PC, BL_MOB and BL_ITEM.
type kind uint8

const (
	kindPlayer kind = iota
	kindMob
	kindItem
	// kindNpc is a script NPC: a fixed object that never walks or fights,
	// drawn as the fork's BL_NPC with objecttype 6 (NPC_EVT_TYPE,
	// clif_bl_type, src/map/clif.cpp:376).
	kindNpc
)

// Entity id ranges the fork reserves: mobs take NPC ids from START_NPC_NUM
// (src/map/npc.hpp:245), floor items from MIN_FLOORITEM (src/map/map.hpp:76),
// and players use the account id (START_ACCOUNT_NUM 2000000,
// src/common/mmo.hpp:176).
const (
	mobIDStart  uint32 = 110000000
	itemIDStart uint32 = 2
)

// appearance is what the two unit packets need. It is filled when the entity
// enters and does not change at M5: no equipment or buff can alter it yet.
type appearance struct {
	job         uint16
	head        uint16
	weapon      uint32
	shield      uint32
	accessory   uint16
	accessory2  uint16
	accessory3  uint16
	headPalette uint16
	bodyPalette uint16
	headDir     uint16
	robe        uint16
	guildID     uint32
	emblem      uint16
	honor       uint16
	virtue      int32
	pkMode      uint8
	sex         uint8
	body        uint16
	level       uint16
	font        uint16
	maxHP       int32
	hp          int32
	isBoss      uint8
	xSize       uint8
	ySize       uint8
	speed       uint16
	sitting     bool
}

// entity is one actor on a map: a player, a mob, or a floor item.
type entity struct {
	id   uint32
	kind kind
	m    *mapState
	x, y uint16
	dir  uint8
	look appearance
	name string
	// entry is the packet that makes this entity appear to one client: the
	// idle unit entry for a player or mob, ZC_ITEM_ENTRY for an item. It is
	// built once and shared, so nothing may mutate it.
	entry []byte

	sess   *gonetSession
	charID uint32

	// known is what this entity's client was told about; only a player has a
	// client, so only a player's set is maintained.
	known map[uint32]bool

	// walkPath is the cells still ahead; stepAt is when the next is due.
	walkPath []cell
	stepAt   int64

	// spawn is the line a mob came from; nil for other kinds.
	spawn *spawnState

	// itemID and amount are a floor item's payload; taken marks a pickup
	// waiting on the database.
	itemID uint32
	amount uint16
	taken  bool

	// stats is the combat matrix. Its values are what the pre-renewal
	// formulas read, filled from the character row or mob_db.yml and
	// recomputed when an equipped item changes.
	stats stats
	// inv is a player's inventory rows, in the slot order the client uses.
	// The shard keeps them so an equip or a use updates the matrix without a
	// database read; every change is written through the repository first.
	inv []persistence.Item
	// loadout is the equipped subset folded into status contributions.
	loadout loadout
	// char is the stored character row of a player. The shard keeps it so a
	// save merges live HP and experience into the same row, and so the map
	// role never re-reads it mid-session.
	char persistence.Character
	// npc is a script NPC's parsed definition; nil for every other kind.
	npc *NPC
	// dlg is a player's open NPC conversation; nil when none runs.
	dlg *dialog
	// storage is a player's kafra rows, read on entry and updated by every
	// move, so the window does not read the database per open.
	storage []persistence.Item
	// fighting marks a mob with a queued swing, so one target does not
	// re-arm the attack timer per hit.
	fighting bool
	// hp is current HP; dead marks HP that reached 0 and has been reported.
	hp   int32
	sp   int32
	dead bool
	// atkDelay is status_data.amotion: the attack animation length, which
	// gates the next attack; atkReady is when the next one may start (the
	// fork's ud->attackabletime, unit.cpp:3005). lastHit is the attacker of
	// the last damage, so exp and the mob's retaliation know whose hit it was.
	atkDelay int32
	atkReady int64
	lastHit  uint32
}

// stats is the damage-relevant part of status_data. The pre-renewal formulas
// read these directly (battle.cpp:3236 onwards); every field is filled once,
// at spawn, because nothing in v1 buffs them.
type stats struct {
	level      int32
	str, agi   int32
	vit, intel int32
	dex, luk   int32
	// def1 is status_get_def's hard defence (the item+base DEF a mob_db
	// "Defense" sets, clif.cpp:5188's def), def2 its soft defence.
	def1, def2 int32
	// hit and flee are the finished status_calc_misc values, not the raw
	// stats: the pre-renewal `#else` is level+DEX and level+AGI, with no
	// +175/+150 constants (status.cpp:2704, :2708).
	hit, flee int32
	// cri is the critical chance in 1/1000, flee2 the lucky-dodge chance in
	// 1/1000. Both are 0 for a mob: enable_critical and enable_perfect_flee
	// name BL_PC (status.cpp:2724, :2737).
	cri, flee2 int32
	// atkMin/atkMax are the weapon attack range battle_calc_base_damage rolls
	// (rhw.atk/rhw.atk2, battle.cpp:2545).
	atkMin, atkMax int32
	// batk is status_base_atk, added after the weapon roll
	// (battle.cpp:2625, status.cpp:2424). A mob's is 0: enable_baseatk is
	// BL_PC|BL_HOM (status.cpp:2432).
	batk int32
	// range is the weapon's attack range in cells.
	rangeCells int32
	// dmotion is status_data.dmotion: how long the flinch lasts, which the
	// damage packet carries as dmgSpeed (clif_damage, battle.cpp:5401).
	dmotion int32
	// amotion is the attack animation length; attackDelayOf floors it and
	// the ZC_STATUS block reports it as ASPD.
	amotion int32
	// player selects the player branch of the vitality-defence roll
	// (battle.cpp:4805 vs :4827) and the player half of status_calc_misc.
	player bool
	// ignoreMelee marks MD_IGNOREMELEE (Modes: IgnoreMelee: true), so short-
	// range weapon hits deal 1 damage (is_infinite_defense, battle.cpp:2901,
	// battle_calc_attack_plant, battle.cpp:4951).
	ignoreMelee   bool
	element       string
	elementLevel  int
	size          string
	weaponSubType string
}

func (e *entity) isPlayer() bool { return e.kind == kindPlayer }

// mapState is one served map: its AOI index, spawns and players.
type mapState struct {
	name    string
	grid    *grid
	spawns  []*spawnState
	players []*entity
}

// appearanceOf turns a stored character into the wire appearance, the fields
// M4's stand entry carried.
func appearanceOf(ch persistence.Character, headDir uint16) appearance {
	sex := uint8(1)
	if ch.Sex == "F" {
		sex = 0
	}
	return appearance{
		job:         ch.Class,
		head:        uint16(ch.Hair),
		weapon:      uint32(ch.Weapon),
		shield:      uint32(ch.Shield),
		accessory:   ch.HeadBottom,
		accessory2:  ch.HeadTop,
		accessory3:  ch.HeadMid,
		headPalette: ch.HairColor,
		bodyPalette: ch.ClothesColor,
		headDir:     headDir,
		robe:        ch.Robe,
		sex:         sex,
		body:        ch.Body,
		level:       ch.BaseLevel,
		// clif_set_unit_idle sends -1 for both unless the actor is a mob with
		// the HP-bar config on; a player always gets -1.
		maxHP: -1,
		hp:    -1,
		xSize: playerGrid,
		ySize: playerGrid,
		speed: protocol.DefaultWalkSpeed,
	}
}

// idleEntry is ZC_NOTIFY_STANDENTRY11 for this appearance.
//
//nolint:gocyclo // one field per wire slot; the struct is the layout
func (a appearance) idleEntry(id, gid uint32, x, y uint16, dir uint8, objectType uint8, name string) []byte {
	pkt, err := protocol.ZCStandEntry{
		ObjectType: objectType, ID: id, GID: gid,
		Speed: a.speed, Job: a.job, Head: a.head, Weapon: a.weapon,
		Shield: a.shield, Accessory: a.accessory, Accessory2: a.accessory2,
		Accessory3: a.accessory3, HeadPalette: a.headPalette,
		BodyPalette: a.bodyPalette, HeadDir: a.headDir, Robe: a.robe,
		GuildID: a.guildID, GEmblemVer: a.emblem, Honor: a.honor,
		Virtue: a.virtue, IsPKModeOn: a.pkMode, Sex: a.sex,
		X: x, Y: y, Dir: dir, XSize: a.xSize, YSize: a.ySize,
		State: a.state(), Level: a.level, Font: a.font,
		MaxHP: a.maxHP, HP: a.hp, IsBoss: a.isBoss, Body: a.body, Name: name,
	}.Encode()
	if err != nil {
		return nil
	}
	return pkt
}

// moveEntry is ZC_NOTIFY_MOVEENTRY11 for the length of a walk.
//
//nolint:gocyclo // one field per wire slot, as above
func (a appearance) moveEntry(id, gid uint32, from, to cell, start uint32, objectType uint8, name string) []byte {
	pkt, err := protocol.ZCMoveEntry{
		ObjectType: objectType, ID: id, GID: gid,
		Speed: a.speed, Job: a.job, Head: a.head, Weapon: a.weapon,
		Shield: a.shield, Accessory: a.accessory, MoveStartTime: start,
		Accessory2: a.accessory2, Accessory3: a.accessory3,
		HeadPalette: a.headPalette, BodyPalette: a.bodyPalette,
		HeadDir: a.headDir, Robe: a.robe, GuildID: a.guildID,
		GEmblemVer: a.emblem, Honor: a.honor, Virtue: a.virtue,
		IsPKModeOn: a.pkMode, Sex: a.sex,
		FromX: from.x, FromY: from.y, ToX: to.x, ToY: to.y,
		XSize: a.xSize, YSize: a.ySize, Level: a.level, Font: a.font,
		MaxHP: a.maxHP, HP: a.hp, IsBoss: a.isBoss, Body: a.body, Name: name,
	}.Encode()
	if err != nil {
		return nil
	}
	return pkt
}

// state is the packet_idle_unit state byte: 2 while sitting, 0 otherwise
// (clif_set_unit_idle writes vd->dead_sit).
func (a appearance) state() uint8 {
	if a.sitting {
		return 2
	}
	return 0
}

// buildEntry builds the appear packet of an entity once it is placed.
func buildEntry(e *entity) {
	switch e.kind {
	case kindItem:
		pkt, err := protocol.ZCItemEntry{
			AID: e.id, ItemID: e.itemID, Identify: 1, X: e.x, Y: e.y,
			Amount: e.amount, SubX: 8, SubY: 8,
		}.Encode()
		if err == nil {
			e.entry = pkt
		}
	default:
		objectType := objectTypeMob
		switch e.kind {
		case kindPlayer:
			objectType = objectTypePC
		case kindNpc:
			objectType = objectTypeNPC
		}
		e.entry = e.look.idleEntry(e.id, e.charID, e.x, e.y, e.dir, objectType, e.name)
	}
}

// itemTypeOf maps an itemdb Type token to the numeric client type
// (clif.cpp itemtype(): IT_HEALING 0, IT_USABLE 2, IT_ETC 3, IT_ARMOR 4,
// IT_WEAPON 5, IT_CARD 6, src/common/mmo.hpp:223-240). Unknown tokens send as
// ETC, which is what the client calls "other".
func itemTypeOf(t string) uint16 {
	switch t {
	case "Healing":
		return 0
	case "Usable":
		return 2
	case "Armor":
		return 4
	case "Weapon":
		return 5
	case "Card":
		return 6
	}
	return 3
}
