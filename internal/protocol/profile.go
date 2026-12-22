package protocol

import (
	"errors"
	"fmt"
	"os"
	"sync/atomic"

	"gopkg.in/yaml.v3"
)

// Direction identifies whether an opcode travels client-to-server or
// server-to-client.
type Direction uint8

const (
	// DirInbound is client to server.
	DirInbound Direction = iota
	// DirOutbound is server to client.
	DirOutbound
)

// OpcodeSpec describes a canonical protocol opcode known to the server roles.
type OpcodeSpec struct {
	Code  uint16
	Dir   Direction
	Table Table
}

// canonicalByName maps rAthena packet names to goAthena's canonical opcodes.
// Any opcode file may remap these names to different wire values without
// editing server code.
var canonicalByName = map[string]OpcodeSpec{
	// Login inbound.
	"CA_LOGIN":                {Code: HeaderCALogin, Dir: DirInbound, Table: TableLogin},
	"CA_LOGIN2":               {Code: HeaderCALogin2, Dir: DirInbound, Table: TableLogin},
	"CA_LOGIN3":               {Code: HeaderCALogin3, Dir: DirInbound, Table: TableLogin},
	"CA_LOGIN4":               {Code: HeaderCALogin4, Dir: DirInbound, Table: TableLogin},
	"CA_LOGIN_PCBANG":         {Code: HeaderCALoginPCBang, Dir: DirInbound, Table: TableLogin},
	"CA_LOGIN_CHANNEL":        {Code: HeaderCALoginChannel, Dir: DirInbound, Table: TableLogin},
	"CA_CONNECT_INFO_CHANGED": {Code: HeaderCAConnectInfoChanged, Dir: DirInbound, Table: TableLogin},
	"CA_EXE_HASHCHECK":        {Code: HeaderCAExeHashCheck, Dir: DirInbound, Table: TableLogin},
	"CA_REQ_HASH":             {Code: HeaderCAReqHash, Dir: DirInbound, Table: TableLogin},

	// Login outbound.
	"AC_ACK_HASH":     {Code: HeaderACAckHash, Dir: DirOutbound},
	"AC_ACCEPT_LOGIN": {Code: HeaderACAcceptLogin, Dir: DirOutbound},
	"AC_REFUSE_LOGIN": {Code: HeaderACRefuseLogin, Dir: DirOutbound},

	// Char inbound.
	"CH_ENTER":                     {Code: HeaderCLReqConnect, Dir: DirInbound, Table: TableChar},
	"CH_SELECT_CHAR":               {Code: HeaderCHSelectChar, Dir: DirInbound, Table: TableChar},
	"CH_MAKE_CHAR":                 {Code: HeaderCHMakeChar, Dir: DirInbound, Table: TableChar},
	"CH_DELETE_CHAR":               {Code: HeaderCHDeleteChar, Dir: DirInbound, Table: TableChar},
	"CH_CHARLIST_REQ":              {Code: HeaderCHCharListReq, Dir: DirInbound, Table: TableChar},
	"CH_REQ_IS_VALID_CHARNAME":     {Code: HeaderCHReqIsValidName, Dir: DirInbound, Table: TableChar},
	"CH_REQ_CHANGE_CHARNAME":       {Code: HeaderCHReqChangeName, Dir: DirInbound, Table: TableChar},
	"CH_REQ_CHANGE_CHARACTER_SLOT": {Code: HeaderCHReqChangeSlot, Dir: DirInbound, Table: TableChar},
	"CH_SELECT_ACCESSIBLE_MAPNAME": {Code: HeaderCHSelectAccessibleMap, Dir: DirInbound, Table: TableChar},
	"CH_DELETE_CHAR3_RESERVED":     {Code: HeaderCHDeleteChar3Reserved, Dir: DirInbound, Table: TableChar},
	"CH_DELETE_CHAR3":              {Code: HeaderCHDeleteChar3, Dir: DirInbound, Table: TableChar},
	"CH_DELETE_CHAR3_CANCEL":       {Code: HeaderCHDeleteChar3Cancel, Dir: DirInbound, Table: TableChar},
	"PING":                         {Code: HeaderPing, Dir: DirInbound, Table: TableChar},

	// Char outbound.
	"HC_ACCEPT_ENTER":              {Code: HeaderHCAcceptEnter, Dir: DirOutbound},
	"HC_REFUSE_ENTER":              {Code: HeaderHCRefuseEnter, Dir: DirOutbound},
	"HC_ACCEPT_MAKECHAR":           {Code: HeaderHCAcceptMakeChar, Dir: DirOutbound},
	"HC_REFUSE_MAKECHAR":           {Code: HeaderHCRefuseMakeChar, Dir: DirOutbound},
	"HC_ACCEPT_DELETECHAR":         {Code: HeaderHCAcceptDelete, Dir: DirOutbound},
	"HC_REFUSE_DELETECHAR":         {Code: HeaderHCRefuseDelete, Dir: DirOutbound},
	"HC_NOTIFY_ZONESVR":            {Code: HeaderHCNotifyZoneSvr, Dir: DirOutbound},
	"HC_DELETE_CHAR3_RESERVED":     {Code: HeaderHCDeleteChar3Reserved, Dir: DirOutbound},
	"HC_DELETE_CHAR3":              {Code: HeaderHCDeleteChar3, Dir: DirOutbound},
	"HC_DELETE_CHAR3_CANCEL":       {Code: HeaderHCDeleteChar3Cancel, Dir: DirOutbound},
	"HC_ACCEPT_ENTER2":             {Code: HeaderHCAcceptEnter2, Dir: DirOutbound},
	"HC_CHARLIST_NOTIFY":           {Code: HeaderHCCharListNotify, Dir: DirOutbound},
	"HC_BLOCK_CHARACTER":           {Code: HeaderHCBlockCharacter, Dir: DirOutbound},
	"HC_ACK_CHARINFO_PER_PAGE":     {Code: HeaderHCAckCharInfoPerPage, Dir: DirOutbound},
	"HC_ACK_IS_VALID_CHARNAME":     {Code: HeaderHCAckIsValidName, Dir: DirOutbound},
	"HC_ACK_CHANGE_CHARNAME":       {Code: HeaderHCAckChangeName, Dir: DirOutbound},
	"HC_ACK_CHANGE_CHARACTER_SLOT": {Code: HeaderHCAckChangeSlot, Dir: DirOutbound},
	"HC_NOTIFY_ACCESSIBLE_MAPNAME": {Code: HeaderHCNotifyAccessibleMap, Dir: DirOutbound},

	// Map inbound.
	"CZ_ENTER":                        {Code: HeaderCZEnter, Dir: DirInbound, Table: TableMap},
	"CZ_REQUEST_MOVE":                 {Code: HeaderCZRequestWalk, Dir: DirInbound, Table: TableMap},
	"CZ_CHANGE_DIRECTION":             {Code: HeaderCZChangeDir, Dir: DirInbound, Table: TableMap},
	"CZ_REQUEST_ACT":                  {Code: HeaderCZActionRequest, Dir: DirInbound, Table: TableMap},
	"CZ_TICK_SEND":                    {Code: HeaderCZTickSend, Dir: DirInbound, Table: TableMap},
	"CZ_NOTIFY_ACTORINIT":             {Code: HeaderCZLoadEndAck, Dir: DirInbound, Table: TableMap},
	"CZ_BLOCKING_PLAY_CANCEL":         {Code: HeaderCZBlockingPlayCancel, Dir: DirInbound, Table: TableMap},
	"CZ_PC_CASH_POINT_ITEMLIST":       {Code: HeaderCZCashPointItemList, Dir: DirInbound, Table: TableMap},
	"CZ_PING_LIVE":                    {Code: HeaderCZPingLive, Dir: DirInbound, Table: TableMap},
	"CZ_RESTART":                      {Code: HeaderCZRestart, Dir: DirInbound, Table: TableMap},
	"CZ_USE_ITEM":                     {Code: HeaderCZUseItem, Dir: DirInbound, Table: TableMap},
	"CZ_REQ_WEAR_EQUIP":               {Code: HeaderCZReqWearEquip, Dir: DirInbound, Table: TableMap},
	"CZ_REQ_TAKEOFF_EQUIP":            {Code: HeaderCZReqTakeoffEquip, Dir: DirInbound, Table: TableMap},
	"CZ_ITEM_PICKUP":                  {Code: HeaderCZItemPickup, Dir: DirInbound, Table: TableMap},
	"CZ_CONTACTNPC":                   {Code: HeaderCZContactNPC, Dir: DirInbound, Table: TableMap},
	"CZ_CHOOSE_MENU":                  {Code: HeaderCZSelectMenu, Dir: DirInbound, Table: TableMap},
	"CZ_REQ_NEXT_SCRIPT":              {Code: HeaderCZNextDialog, Dir: DirInbound, Table: TableMap},
	"CZ_INPUT_EDITDLG":                {Code: HeaderCZInputEditDlg, Dir: DirInbound, Table: TableMap},
	"CZ_CLOSE_DIALOG":                 {Code: HeaderCZCloseDialog, Dir: DirInbound, Table: TableMap},
	"CZ_MOVE_ITEM_FROM_BODY_TO_STORE": {Code: HeaderCZMoveToStorage, Dir: DirInbound, Table: TableMap},
	"CZ_MOVE_ITEM_FROM_STORE_TO_BODY": {Code: HeaderCZMoveFromStorage, Dir: DirInbound, Table: TableMap},
	"CZ_CLOSE_STORE":                  {Code: HeaderCZCloseStorage, Dir: DirInbound, Table: TableMap},

	// Map outbound.
	"ZC_ACCEPT_ENTER":           {Code: HeaderZCAcceptEnter, Dir: DirOutbound},
	"ZC_REFUSE_ENTER":           {Code: HeaderZCRefuseEnter, Dir: DirOutbound},
	"ZC_NOTIFY_PLAYERMOVE":      {Code: HeaderZCNotifyMove, Dir: DirOutbound},
	"ZC_CHANGE_DIRECTION":       {Code: HeaderZCChangeDir, Dir: DirOutbound},
	"ZC_NOTIFY_VANISH":          {Code: HeaderZCNotifyVanish, Dir: DirOutbound},
	"ZC_NPCACK_MAPMOVE":         {Code: HeaderZCNpcAckMapMove, Dir: DirOutbound},
	"ZC_NPCACK_SERVERMOVE":      {Code: HeaderZCNpcAckServerMove, Dir: DirOutbound},
	"SC_NOTIFY_BAN":             {Code: HeaderSCNotifyBan, Dir: DirOutbound},
	"ZC_LONGLONGPAR_CHANGE":     {Code: HeaderZCLongLongParChange, Dir: DirOutbound},
	"ZC_NOTIFY_TIME":            {Code: HeaderZCNotifyTime, Dir: DirOutbound},
	"ZC_PAR_CHANGE":             {Code: HeaderZCParChange, Dir: DirOutbound},
	"ZC_LONGPAR_CHANGE":         {Code: HeaderZCLongParChange, Dir: DirOutbound},
	"ZC_NOTIFY_STANDENTRY":      {Code: HeaderZCNotifyStandEntry, Dir: DirOutbound},
	"ZC_NOTIFY_MOVEENTRY":       {Code: HeaderZCNotifyMoveEntry, Dir: DirOutbound},
	"ZC_NOTIFY_ACT":             {Code: HeaderZCNotifyAct, Dir: DirOutbound},
	"ZC_ITEM_ENTRY":             {Code: HeaderZCItemEntry, Dir: DirOutbound},
	"ZC_ITEM_FALL_ENTRY":        {Code: HeaderZCItemFallEntry, Dir: DirOutbound},
	"ZC_ITEM_DISAPPEAR":         {Code: HeaderZCItemDisappear, Dir: DirOutbound},
	"ZC_COUPLESTATUS":           {Code: HeaderZCCoupleStatus, Dir: DirOutbound},
	"ZC_ITEM_PICKUP_ACK":        {Code: HeaderZCItemPickupAck, Dir: DirOutbound},
	"ZC_USE_ITEM_ACK":           {Code: HeaderZCUseItemAck, Dir: DirOutbound},
	"ZC_REQ_WEAR_EQUIP_ACK":     {Code: HeaderZCReqWearEquipAck, Dir: DirOutbound},
	"ZC_REQ_TAKEOFF_EQUIP_ACK":  {Code: HeaderZCReqTakeoffEquipAck, Dir: DirOutbound},
	"ZC_STATUS":                 {Code: HeaderZCStatus, Dir: DirOutbound},
	"ZC_NOTIFY_EFFECT":          {Code: HeaderZCNotifyEffect, Dir: DirOutbound},
	"ZC_SAY_DIALOG":             {Code: HeaderZCSayDialog, Dir: DirOutbound},
	"ZC_WAIT_DIALOG":            {Code: HeaderZCWaitDialog, Dir: DirOutbound},
	"ZC_MENU_LIST":              {Code: HeaderZCMenuList, Dir: DirOutbound},
	"ZC_CLOSE_DIALOG":           {Code: HeaderZCCloseDialog, Dir: DirOutbound},
	"ZC_OPEN_EDITDLG":           {Code: HeaderZCOpenEditDlg, Dir: DirOutbound},
	"ZC_INVENTORY_START":        {Code: HeaderZCInventoryStart, Dir: DirOutbound},
	"ZC_INVENTORY_END":          {Code: HeaderZCInventoryEnd, Dir: DirOutbound},
	"ZC_ITEMLIST_NORMAL":        {Code: HeaderZCItemListNormal, Dir: DirOutbound},
	"ZC_ITEMLIST_EQUIP":         {Code: HeaderZCItemListEquip, Dir: DirOutbound},
	"ZC_STORE_ITEM_COUNT":       {Code: HeaderZCStoreItemCount, Dir: DirOutbound},
	"ZC_ADD_ITEM_TO_STORE":      {Code: HeaderZCAddItemToStore, Dir: DirOutbound},
	"ZC_DELETE_ITEM_FROM_STORE": {Code: HeaderZCDeleteItemFromStore, Dir: DirOutbound},
	"ZC_CLOSE_STORE":            {Code: HeaderZCCloseStore, Dir: DirOutbound},
	"ZC_DELETE_ITEM_FROM_BODY":  {Code: HeaderZCDeleteItemFromBody, Dir: DirOutbound},
}

// LookupCanonical returns the canonical spec for a named rAthena opcode.
func LookupCanonical(name string) (OpcodeSpec, bool) {
	spec, ok := canonicalByName[name]
	return spec, ok
}

// Profile holds a complete, immutable client-version opcode mapping and
// framing length table for all three server roles.
type Profile struct {
	PacketVersion      int
	inboundLengths     [3]map[uint16]int
	inboundToCanonical [3]map[uint16]uint16
	outboundLengths    map[uint16]int
	outboundToWire     map[uint16]uint16
}

// profileFile is the YAML representation loaded by LoadProfileFile.
type profileFile struct {
	PacketVersion  int               `yaml:"packet_version"`
	InheritDefault *bool             `yaml:"inherit_default,omitempty"`
	Opcodes        map[string]uint16 `yaml:"opcodes,omitempty"`
	Inbound        inboundFile       `yaml:"inbound,omitempty"`
	Outbound       map[uint16]int    `yaml:"outbound,omitempty"`
}

type inboundFile struct {
	Login map[uint16]int `yaml:"login,omitempty"`
	Char  map[uint16]int `yaml:"char,omitempty"`
	Map   map[uint16]int `yaml:"map,omitempty"`
}

var activeProfile atomic.Pointer[Profile]

// SetActiveProfile installs p as the process-wide opcode profile. Passing nil
// restores the built-in PACKETVER 20250604 defaults.
func SetActiveProfile(p *Profile) {
	activeProfile.Store(p)
}

// ActiveProfile returns the currently installed profile, or nil when using the
// built-in PACKETVER 20250604 defaults.
func ActiveProfile() *Profile {
	return activeProfile.Load()
}

// ActivePacketVersion returns the active profile's packet version, or the
// built-in PacketVersion when no custom profile is installed.
func ActivePacketVersion() int {
	if p := activeProfile.Load(); p != nil && p.PacketVersion > 0 {
		return p.PacketVersion
	}
	return PacketVersion
}

// DefaultProfile builds a Profile copy of the compiled-in PACKETVER 20250604
// tables.
func DefaultProfile() *Profile {
	return &Profile{
		PacketVersion: PacketVersion,
		inboundLengths: [3]map[uint16]int{
			cloneLenMap(loginInboundLengths),
			cloneLenMap(charInboundLengths),
			cloneLenMap(mapInboundLengths),
		},
		outboundLengths: cloneLenMap(outgoingLengths),
	}
}

// LoadProfileFile reads and parses a YAML opcode configuration file.
func LoadProfileFile(path string) (*Profile, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // operator-configured opcode file path
	if err != nil {
		return nil, fmt.Errorf("protocol: read opcode profile %q: %w", path, err)
	}
	p, err := ParseProfile(raw)
	if err != nil {
		return nil, fmt.Errorf("protocol: parse opcode profile %q: %w", path, err)
	}
	return p, nil
}

// ParseProfile parses a YAML opcode configuration.
func ParseProfile(raw []byte) (*Profile, error) {
	var f profileFile
	if err := yaml.Unmarshal(raw, &f); err != nil {
		return nil, err
	}
	if f.PacketVersion <= 0 {
		return nil, errors.New("packet_version must be positive")
	}

	hasFullTables := len(f.Inbound.Login) > 0 || len(f.Inbound.Char) > 0 || len(f.Inbound.Map) > 0
	inherit := !hasFullTables
	if f.InheritDefault != nil {
		inherit = *f.InheritDefault
	}

	p := newBaseProfile(f.PacketVersion, inherit)
	mergeLenMap(p.inboundLengths[TableLogin], f.Inbound.Login)
	mergeLenMap(p.inboundLengths[TableChar], f.Inbound.Char)
	mergeLenMap(p.inboundLengths[TableMap], f.Inbound.Map)
	mergeLenMap(p.outboundLengths, f.Outbound)

	if err := applyOpcodeRemaps(p, f.Opcodes, f.Inbound, f.Outbound); err != nil {
		return nil, err
	}
	return p, nil
}

func newBaseProfile(version int, inherit bool) *Profile {
	if inherit {
		p := DefaultProfile()
		p.PacketVersion = version
		return p
	}
	return &Profile{
		PacketVersion: version,
		inboundLengths: [3]map[uint16]int{
			make(map[uint16]int),
			make(map[uint16]int),
			make(map[uint16]int),
		},
		outboundLengths: make(map[uint16]int),
	}
}

func applyOpcodeRemaps(p *Profile, remaps map[string]uint16, explicitIn inboundFile, explicitOut map[uint16]int) error {
	for name, wire := range remaps {
		spec, ok := canonicalByName[name]
		if !ok {
			return fmt.Errorf("unknown opcode name %q", name)
		}
		if spec.Dir == DirInbound {
			if p.inboundToCanonical[spec.Table] == nil {
				p.inboundToCanonical[spec.Table] = make(map[uint16]uint16)
			}
			p.inboundToCanonical[spec.Table][wire] = spec.Code
			if !hasExplicitInbound(explicitIn, spec.Table, wire) {
				if n, ok := defaultInboundLength(spec.Table, spec.Code); ok {
					p.inboundLengths[spec.Table][wire] = n
				}
			}
			continue
		}
		if p.outboundToWire == nil {
			p.outboundToWire = make(map[uint16]uint16)
		}
		p.outboundToWire[spec.Code] = wire
		if _, exists := explicitOut[wire]; !exists {
			if n, ok := outgoingLengths[spec.Code]; ok {
				p.outboundLengths[wire] = n
			}
		}
	}
	return nil
}

func hasExplicitInbound(in inboundFile, t Table, wire uint16) bool {
	var m map[uint16]int
	switch t {
	case TableLogin:
		m = in.Login
	case TableChar:
		m = in.Char
	case TableMap:
		m = in.Map
	}
	_, ok := m[wire]
	return ok
}

func defaultInboundLength(t Table, code uint16) (int, bool) {
	var m map[uint16]int
	switch t {
	case TableLogin:
		m = loginInboundLengths
	case TableChar:
		m = charInboundLengths
	case TableMap:
		m = mapInboundLengths
	default:
		return 0, false
	}
	n, ok := m[code]
	return n, ok
}

// InboundTable returns the wire-opcode length table for role t.
func (p *Profile) InboundTable(t Table) map[uint16]int {
	if t < TableLogin || t > TableMap {
		return nil
	}
	return p.inboundLengths[t]
}

// InCanonical maps an inbound wire opcode to its canonical Header* opcode.
func (p *Profile) InCanonical(t Table, wire uint16) uint16 {
	if t < TableLogin || t > TableMap {
		return wire
	}
	if m := p.inboundToCanonical[t]; m != nil {
		if canon, ok := m[wire]; ok {
			return canon
		}
	}
	return wire
}

// OutWire maps a canonical outbound Header* opcode to the configured wire opcode.
func (p *Profile) OutWire(canonical uint16) uint16 {
	if p == nil || p.outboundToWire == nil {
		return canonical
	}
	if wire, ok := p.outboundToWire[canonical]; ok {
		return wire
	}
	return canonical
}

// OutLength returns the declared wire length for an outbound wire opcode.
func (p *Profile) OutLength(wire uint16) (int, bool) {
	if p == nil {
		n, ok := outgoingLengths[wire]
		return n, ok
	}
	n, ok := p.outboundLengths[wire]
	return n, ok
}

// OutWire resolves a canonical outbound opcode against the active profile.
func OutWire(canonical uint16) uint16 {
	if p := activeProfile.Load(); p != nil {
		return p.OutWire(canonical)
	}
	return canonical
}

// putOpcode writes the active profile's wire opcode for canonical into b.
func putOpcode(b []byte, canonical uint16) {
	putLE16(b, OutWire(canonical))
}

func cloneLenMap(src map[uint16]int) map[uint16]int {
	dst := make(map[uint16]int, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func mergeLenMap(dst, src map[uint16]int) {
	for k, v := range src {
		dst[k] = v
	}
}
