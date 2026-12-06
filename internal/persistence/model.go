package persistence

import "database/sql"

// This file holds the legacy row types the repositories read and write. Field
// names and types mirror third_party/rathenaThailand/sql-files/main.sql; the
// `char` table's reserved column names (int, rename, body) are quoted
// explicitly in the queries rather than relying on the driver.

// Account is one `login` row.
type Account struct {
	AccountID      uint32
	UserID         string
	UserPass       string
	Sex            string
	Email          string
	GroupID        int8
	State          uint32
	UnbanTime      uint32
	ExpirationTime uint32
	LoginCount     uint32
	LastLogin      sql.NullTime
	LastIP         string
	Birthdate      sql.NullTime
	CharacterSlots uint8
	WebAuthToken   string
	WebAuthEnabled uint8
}

// Character is the subset of one `char` row v1 needs.
type Character struct {
	CharID        uint32
	AccountID     uint32
	Slot          uint8 // char_num
	Name          string
	Class         uint16
	BaseLevel     uint16
	JobLevel      uint16
	BaseExp       uint64
	JobExp        uint64
	Zeny          uint32
	Str           uint16
	Agi           uint16
	Vit           uint16
	Int           uint16
	Dex           uint16
	Luk           uint16
	MaxHP         uint32
	HP            uint32
	MaxSP         uint32
	SP            uint32
	StatusPoint   uint32
	SkillPoint    uint32
	Hair          uint8
	HairColor     uint16
	ClothesColor  uint16
	Body          uint16
	Weapon        uint16
	Shield        uint16
	HeadTop       uint16
	HeadMid       uint16
	HeadBottom    uint16
	Robe          uint16
	LastMap       string
	LastX         uint16
	LastY         uint16
	SaveMap       string
	SaveX         uint16
	SaveY         uint16
	DeleteDate    uint32
	Sex           string
	BaseDirection uint8
}

// Item is one inventory or storage row, identical in shape for both tables.
type Item struct {
	ID           uint32
	OwnerID      uint32 // char_id for inventory, account_id for storage
	NameID       uint32
	Amount       uint16
	Equip        uint32
	Identify     int16
	Refine       uint8
	Attribute    uint8
	Cards        [4]uint32
	ExpireTime   uint32
	Bound        uint8
	UniqueID     uint64
	EnchantGrade uint8
}
