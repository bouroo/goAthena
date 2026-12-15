package protocol

// The enum _sp values the map role sends. They are the wire varID of
// ZC_PAR_CHANGE / ZC_LONGPAR_CHANGE (src/map/map.hpp enum _sp).
const (
	SPSpeed       uint16 = 0
	SPBaseExp     uint16 = 1
	SPJobExp      uint16 = 2
	SPHP          uint16 = 5
	SPMaxHP       uint16 = 6
	SPSP          uint16 = 7
	SPMaxSP       uint16 = 8
	SPStatusPoint uint16 = 9
	SPBaseLevel   uint16 = 11
	SPSkillPoint  uint16 = 12
	// The six stored attributes, in enum order (SP_STR 13 .. SP_LUK 18).
	SPStr  uint16 = 13
	SPAgi  uint16 = 14
	SPVit  uint16 = 15
	SPInt  uint16 = 16
	SPDex  uint16 = 17
	SPLuk  uint16 = 18
	SPZeny uint16 = 20
	// SPWeight and SPMaxWeight are the inventory load the status window shows
	// (SP_WEIGHT 24, SP_MAXWEIGHT 25).
	SPWeight    uint16 = 24
	SPMaxWeight uint16 = 25
	// SPNextBaseExp and SPNextJobExp are the requirement of the next level,
	// not a stored value.
	SPNextBaseExp uint16 = 22
	SPNextJobExp  uint16 = 23
	SPJobLevel    uint16 = 55
	// The derived status values clif_updatestatus reports after a status
	// recalculation (enum _sp, src/map/map.hpp:509-510).
	SPAtk1     uint16 = 41
	SPAtk2     uint16 = 42
	SPHit      uint16 = 49
	SPFlee1    uint16 = 50
	SPFlee2    uint16 = 51
	SPCritical uint16 = 52
	SPASPD     uint16 = 53
)

// DefaultWalkSpeed is DEFAULT_WALK_SPEED from src/common/mmo.hpp.
const DefaultWalkSpeed uint16 = 150
