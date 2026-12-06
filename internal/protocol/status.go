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
	SPZeny        uint16 = 20
	// SPNextBaseExp and SPNextJobExp are the requirement of the next level,
	// not a stored value.
	SPNextBaseExp uint16 = 22
	SPNextJobExp  uint16 = 23
	SPJobLevel    uint16 = 55
)

// DefaultWalkSpeed is DEFAULT_WALK_SPEED from src/common/mmo.hpp.
const DefaultWalkSpeed uint16 = 150
