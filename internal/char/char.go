// Package char serves the char role: the character list, character creation
// and deletion, and the handoff to a map server.
//
// The client reaches this role straight after the login role: it connects to
// the char server and sends the login ids the login server handed out. The
// char role checks them against the session the login role minted, then serves
// the character list.
package char

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"go.opentelemetry.io/otel/trace"

	gonet "github.com/bouroo/goAthena/internal/net"
	"github.com/bouroo/goAthena/internal/persistence"
	"github.com/bouroo/goAthena/internal/platform/telemetry"
	"github.com/bouroo/goAthena/internal/protocol"
	"github.com/bouroo/goAthena/internal/session"
	"github.com/bouroo/goAthena/internal/zone"
)

// dbTracer scopes the char role's database child spans.
var dbTracer = telemetry.Tracer("goathena.char")

// MaxChars is MAX_CHARS at PACKETVER 20250604.
const MaxChars = 15

// MinChars is MIN_CHARS: the slots an account has without a premium service.
const MinChars = 15

// NameMinLength is char_athena.conf's char_name_min_length.
const NameMinLength = 4

// StartPoint is where a new character is created. The zero value means
// char_athena.conf's start_point_pre, the pre-renewal training ground
// (new_1-1, 53,111) — which the shipped map_cache.dat does not cover, so a
// deployment that wants cell validation sets it to a cached map.
type StartPoint struct {
	Map  string
	X, Y uint16
}

// defaultStartPoint is char_athena.conf's start_point_pre.
var defaultStartPoint = StartPoint{Map: "new_1-1", X: 53, Y: 111}

// StartItem is one starting-inventory row: conf/char_athena.conf's
// `start_items: <id>,<amount>,<position>` triple. Position is the EQP_* mask
// the row is created equipped with, 0 for a loose item.
type StartItem struct {
	ItemID uint32
	Amount uint16
	Equip  uint32
}

// Characters is the character repository the role needs.
type Characters interface {
	ListByAccount(ctx context.Context, accountID uint32) ([]persistence.Character, error)
	ByID(ctx context.Context, charID uint32) (persistence.Character, error)
	BySlot(ctx context.Context, accountID uint32, slot uint8) (persistence.Character, error)
	NameTaken(ctx context.Context, name string) (bool, error)
	Create(ctx context.Context, ch persistence.Character) (uint32, error)
	MarkDeleted(ctx context.Context, charID uint32, when uint32) error
	Rename(ctx context.Context, charID uint32, name string) error
	MoveSlot(ctx context.Context, charID uint32, fromSlot, toSlot uint8, swapCharID uint32) error
}

// Accounts reads the account row a deletion key is checked against.
type Accounts interface {
	ByID(ctx context.Context, accountID uint32) (persistence.Account, error)
}

// Inventory seeds a new character's starting items, which rAthena's char
// server inserts right after the character row (src/char/char.cpp:1518).
// persistence.Items satisfies it.
type Inventory interface {
	InsertInventory(ctx context.Context, charID uint32, it persistence.Item) (uint32, error)
}

// The delete-key modes, from the fork's char.hpp. rAthena's char_del_option
// picks one of them; char_athena.conf sets 2.
const (
	deleteByEmail     uint8 = 1
	deleteByBirthdate uint8 = 2
)

// Server serves the char role.
type Server struct {
	// Characters reads and writes the legacy character tables.
	Characters Characters
	// Accounts reads the account row.
	Accounts Accounts
	// Sessions holds the login sessions the login role minted.
	Sessions session.Store
	// Zones resolves the map server that serves a map.
	Zones *zone.Directory
	// CharSlots is the number of slots an account may use. Zero means
	// MinChars.
	CharSlots uint8
	// DeleteOption is the delete-key mode: deleteByEmail or
	// deleteByBirthdate. Zero means deleteByBirthdate, which is what the
	// fork's char_athena.conf selects.
	DeleteOption uint8
	// Start is where a new character is created. An empty map means
	// defaultStartPoint.
	Start StartPoint
	// StartItems are the rows a new character's inventory begins with:
	// char_athena.conf's start_items, an item id, a count and the EQP_* mask
	// it is created equipped with. Nil writes nothing.
	StartItems []StartItem
	// Inventory writes them. Nil skips the seed, which keeps a test that
	// does not care about the kit from needing a repository.
	Inventory Inventory
	// Log receives the server's own events.
	Log *slog.Logger
}

// state is the per-connection state of the char role.
type state struct {
	accountID uint32
	loginID1  uint32
	loginID2  uint32
	sex       uint8
	authed    bool
	// account is the account row, loaded once when the client connects.
	account persistence.Account
	// traceParent is the login session's W3C traceparent, linked from child spans.
	traceParent string
}

// Handle serves one decoded client frame. ctx carries the frame's span, so the
// role's database child spans link to goathena.frame.
func (s *Server) Handle(ctx context.Context, sess *gonet.Session, f protocol.Frame) error {
	st, ok := sess.State.(*state)
	if !ok {
		st = &state{}
		sess.State = st
	}

	switch f.Opcode {
	case protocol.HeaderCLReqConnect:
		return s.handleConnect(ctx, sess, st, f)
	case protocol.HeaderCHSelectChar:
		return s.handleSelect(ctx, sess, st, f)
	case protocol.HeaderCHMakeChar:
		return s.handleMake(ctx, sess, st, f)
	case protocol.HeaderCHDeleteChar:
		return s.handleDelete(ctx, sess, st, f)
	case protocol.HeaderCHDeleteChar3Reserved:
		return s.handleDeleteReserve(ctx, sess, st, f)
	case protocol.HeaderCHDeleteChar3:
		return s.handleDeleteAccept(ctx, sess, st, f)
	case protocol.HeaderCHDeleteChar3Cancel:
		return s.handleDeleteCancel(ctx, sess, st, f)
	case protocol.HeaderCHCharListReq:
		return s.sendCharListPerPage(ctx, sess, st)
	case protocol.HeaderCHReqIsValidName:
		return s.handleReqIsValidName(ctx, sess, st, f)
	case protocol.HeaderCHReqChangeName:
		return s.handleReqChangeName(ctx, sess, st, f)
	case protocol.HeaderCHReqChangeSlot:
		return s.handleReqChangeSlot(ctx, sess, st, f)
	case protocol.HeaderCHSelectAccessibleMap:
		return s.handleSelectAccessibleMap(ctx, sess, st, f)
	case protocol.HeaderPing:
		return nil
	default:
		return fmt.Errorf("char: unexpected opcode 0x%04X", f.Opcode)
	}
}

// Closed releases the per-connection state.
func (s *Server) Closed(*gonet.Session) {}

// handleConnect authenticates the client against the session the login role
// minted and sends the character list.
func (s *Server) handleConnect(ctx context.Context, sess *gonet.Session, st *state, f protocol.Frame) error {
	conn, err := protocol.DecodeCLReqConnect(f.Body)
	if err != nil {
		return err
	}

	record, found, err := s.Sessions.Get(ctx, conn.AccountID)
	if err != nil {
		return err
	}
	if !found || record.LoginID1 != conn.LoginID1 || record.LoginID2 != conn.LoginID2 || record.Sex != conn.Sex {
		s.log().Warn("char session refused", "account", conn.AccountID)
		if err := s.refuseEnter(sess); err != nil {
			return err
		}
		return errors.New("char: session refused")
	}

	acc, err := s.Accounts.ByID(ctx, conn.AccountID)
	if err != nil {
		return err
	}
	st.account = acc
	st.accountID = conn.AccountID
	st.loginID1 = conn.LoginID1
	st.loginID2 = conn.LoginID2
	st.sex = conn.Sex
	st.traceParent = record.TraceParent
	st.authed = true

	// rAthena echoes the account id back before the character list.
	if err := sess.Send(accountIDBytes(conn.AccountID)); err != nil {
		return err
	}
	s.log().Info("char session accepted", "account", conn.AccountID)
	return s.sendCharList(ctx, sess, st)
}

// traceLinkOptions returns a span link back to the login session's trace when
// one was recorded.
func traceLinkOptions(traceParent string) []trace.SpanStartOption {
	if traceParent == "" {
		return nil
	}
	link := trace.LinkFromContext(telemetry.ExtractTraceParent(context.Background(), traceParent))
	if !link.SpanContext.IsValid() {
		return nil
	}
	return []trace.SpanStartOption{trace.WithLinks(link)}
}

// sendCharList sends the character list the way rAthena does: the slot layout
// first, then the list itself, the page count and the blocked characters.
func (s *Server) sendCharList(ctx context.Context, sess *gonet.Session, st *state) error {
	if !st.authed {
		return errors.New("char: not authenticated")
	}

	ctx, span := dbTracer.Start(ctx, "db.char.list", traceLinkOptions(st.traceParent)...)
	chars, err := s.Characters.ListByAccount(ctx, st.accountID)
	span.End()
	if err != nil {
		return err
	}
	slots := s.charSlots(st)

	layout, err := protocol.HCACceptEnter2{
		Normal:     MinChars,
		Premium:    0,
		Billing:    0,
		Producible: slots,
		Total:      MaxChars,
	}.Encode()
	if err != nil {
		return err
	}
	if err := sess.Send(layout); err != nil {
		return err
	}

	infos := make([]protocol.CharacterInfo, 0, len(chars))
	for _, c := range chars {
		infos = append(infos, characterInfo(c))
	}
	list, err := protocol.HCAcceptEnter{
		Total:        MaxChars,
		PremiumStart: MinChars,
		PremiumEnd:   MinChars,
		Characters:   infos,
	}.Encode()
	if err != nil {
		return err
	}
	if err := sess.Send(list); err != nil {
		return err
	}

	// The client counts three characters per page.
	pages := uint32(slots / 3)
	if pages == 0 {
		pages = 1
	}
	notify, err := protocol.HCCharListNotify{Total: pages}.Encode()
	if err != nil {
		return err
	}
	if err := sess.Send(notify); err != nil {
		return err
	}

	// The blocked character list is always sent, empty when nothing is
	// blocked.
	blocked, err := protocol.HCBlockCharacter{}.Encode()
	if err != nil {
		return err
	}
	return sess.Send(blocked)
}

// sendCharListPerPage answers CH_CHARLIST_REQ (0x09A1) with
// HC_ACK_CHARINFO_PER_PAGE (0x0B72), matching chclif_mmo_send099d
// (src/char/char_clif.cpp:454-472). When exactly three characters are sent,
// rAthena follows with an empty packet because the client triggers finalization
// only when count != 3.
func (s *Server) sendCharListPerPage(ctx context.Context, sess *gonet.Session, st *state) error {
	if !st.authed {
		return errors.New("char: not authenticated")
	}

	ctx, span := dbTracer.Start(ctx, "db.char.list", traceLinkOptions(st.traceParent)...)
	chars, err := s.Characters.ListByAccount(ctx, st.accountID)
	span.End()
	if err != nil {
		return err
	}
	infos := make([]protocol.CharacterInfo, 0, len(chars))
	for _, c := range chars {
		infos = append(infos, characterInfo(c))
	}
	pkt, err := protocol.HCAckCharInfoPerPage{Characters: infos}.Encode()
	if err != nil {
		return err
	}
	if err := sess.Send(pkt); err != nil {
		return err
	}
	if len(infos) == 3 {
		empty, err := protocol.HCAckCharInfoPerPage{}.Encode()
		if err != nil {
			return err
		}
		return sess.Send(empty)
	}
	return nil
}

// handleSelect sends the client to the map server that serves the character's
// map.
func (s *Server) handleSelect(ctx context.Context, sess *gonet.Session, st *state, f protocol.Frame) error {
	if !st.authed {
		return errors.New("char: not authenticated")
	}
	sel, err := protocol.DecodeCHSelectChar(f.Body)
	if err != nil {
		return err
	}

	ctx, span := dbTracer.Start(ctx, "db.char.load", traceLinkOptions(st.traceParent)...)
	ch, err := s.Characters.BySlot(ctx, st.accountID, sel.Slot)
	span.End()
	if err != nil {
		s.log().Warn("character select failed", "account", st.accountID, "slot", sel.Slot, "err", err)
		return s.refuseEnter(sess)
	}

	// The fork sends last_point, which the map server also places the
	// character on (src/char/char_clif.cpp:907, pc_authok). Sending the save
	// point when they differ would make the client load one map's tiles
	// while the map server put it on another.
	mapName := ch.LastMap
	if mapName == "" {
		mapName = ch.SaveMap
	}
	endpoint, found, err := s.Zones.Endpoint(ctx, mapName)
	if err != nil {
		return err
	}
	if !found {
		s.log().Error("no map server serves this map", "map", mapName)
		return s.refuseEnter(sess)
	}
	ip, ok := endpoint.IPv4()
	if !ok {
		s.log().Error("zone endpoint is not an ipv4 address", "endpoint", endpoint.Addr())
		return s.refuseEnter(sess)
	}

	pkt, err := protocol.HCNotifyZoneSvr{
		CID:     ch.CharID,
		MapName: mapName + ".gat",
		IP:      ip,
		Port:    endpoint.Port,
	}.Encode()
	if err != nil {
		return err
	}
	s.log().Info("character selected", "account", st.accountID, "char", ch.CharID, "map", mapName)
	return sess.Send(pkt)
}

// handleMake creates a character.
func (s *Server) handleMake(ctx context.Context, sess *gonet.Session, st *state, f protocol.Frame) error {
	if !st.authed {
		return errors.New("char: not authenticated")
	}
	mk, err := protocol.DecodeCHMakeChar(f.Body)
	if err != nil {
		return err
	}

	switch {
	case !validName(mk.Name):
		return s.refuseMake(sess, refuseMakeDenied)
	case mk.Slot >= s.charSlots(st):
		return s.refuseMake(sess, refuseMakeNoSlot)
	case mk.Sex > 1:
		return s.refuseMake(sess, refuseMakeDenied)
	}

	ctx, span := dbTracer.Start(ctx, "db.char.create")
	taken, err := s.Characters.NameTaken(ctx, mk.Name)
	if err != nil {
		span.End()
		return err
	}
	if taken {
		span.End()
		return s.refuseMake(sess, refuseMakeNameTaken)
	}
	start := s.Start
	if start.Map == "" {
		start = defaultStartPoint
	}

	ch := persistence.Character{
		AccountID: st.accountID,
		Slot:      mk.Slot,
		Name:      mk.Name,
		Class:     uint16(mk.Job), //nolint:gosec // the job id fits a class id
		Str:       1,
		Agi:       1,
		Vit:       1,
		Int:       1,
		Dex:       1,
		Luk:       1,
		MaxHP:     40,
		HP:        40,
		MaxSP:     11,
		SP:        11,
		Hair:      uint8(mk.HairStyle), //nolint:gosec // the hair style is an index
		HairColor: mk.HairColor,
		Body:      uint16(mk.Job), //nolint:gosec // the job id fits a body type
		LastMap:   start.Map,
		LastX:     start.X,
		LastY:     start.Y,
		SaveMap:   start.Map,
		SaveX:     start.X,
		SaveY:     start.Y,
		Sex:       sexLetter(mk.Sex),
	}
	charID, err := s.Characters.Create(ctx, ch)
	if err != nil {
		span.End()
		return err
	}
	ch.CharID = charID
	err = s.seedStartItems(ctx, charID)
	span.End()
	if err != nil {
		return err
	}

	pkt, err := protocol.HCAcceptMakeChar{Character: characterInfo(ch)}.Encode()
	if err != nil {
		return err
	}
	s.log().Info("character created", "account", st.accountID, "char", charID, "name", mk.Name)
	return sess.Send(pkt)
}

// seedStartItems inserts the configured kit, the way char_make_new_char does
// right after the character row (src/char/char.cpp:1518): one inventory row per
// triple, identified, with the equip mask the config names.
func (s *Server) seedStartItems(ctx context.Context, charID uint32) error {
	if s.Inventory == nil {
		return nil
	}
	for _, it := range s.StartItems {
		if _, err := s.Inventory.InsertInventory(ctx, charID, persistence.Item{
			NameID: it.ItemID, Amount: it.Amount, Equip: it.Equip, Identify: 1,
		}); err != nil {
			return fmt.Errorf("char: seed start item %d: %w", it.ItemID, err)
		}
	}
	return nil
}

// handleDelete schedules a character for deletion. The client proves the
// request with the account's e-mail address or birthdate.
func (s *Server) handleDelete(ctx context.Context, sess *gonet.Session, st *state, f protocol.Frame) error {
	if !st.authed {
		return errors.New("char: not authenticated")
	}
	del, err := protocol.DecodeCHDeleteChar(f.Body)
	if err != nil {
		return err
	}

	ctx, span := dbTracer.Start(ctx, "db.char.load")
	ch, err := s.Characters.ByID(ctx, del.CID)
	span.End()
	if err != nil || ch.AccountID != st.accountID {
		return s.refuseDelete(sess, refuseDeleteInvalidSlot)
	}

	acc, err := s.Accounts.ByID(ctx, st.accountID)
	if err != nil {
		return err
	}
	if !deleteKeyMatches(s.deleteOption(), del.Key, acc) {
		return s.refuseDelete(sess, refuseDeleteWrongKey)
	}

	// rAthena keeps the row and sets delete_date; the cleanup pass removes it
	// later.
	if err := s.Characters.MarkDeleted(ctx, ch.CharID, uint32(time.Now().Unix())); err != nil { //nolint:gosec // a unix timestamp fits
		return err
	}
	pkt, err := protocol.HCAcceptDelete{}.Encode()
	if err != nil {
		return err
	}
	s.log().Info("character deleted", "account", st.accountID, "char", ch.CharID)
	return sess.Send(pkt)
}

// Delete-trio result codes from chclif_parse_char_delete2_*
// (src/char/char_clif.cpp:588-778).
const (
	deleteReserveQueued   int32 = 0
	deleteReserveOK       int32 = 1
	deleteReserveNotFound int32 = 3

	deleteAcceptOK       int32 = 1
	deleteAcceptNotFound int32 = 3
	deleteAcceptWrongKey int32 = 5

	deleteCancelOK       int32 = 1
	deleteCancelNotFound int32 = 2
)

// charDeleteDelaySeconds is char_athena.conf's char_del_delay default (24h).
const charDeleteDelaySeconds uint32 = 86400

// handleDeleteReserve is CH_DELETE_CHAR3_RESERVED (0x0827): marks a character
// as queued for deletion and answers 0x0828 with the remaining delay seconds
// (PACKETVER_CHAR_DELETEDATE is enabled at 20250604).
func (s *Server) handleDeleteReserve(ctx context.Context, sess *gonet.Session, st *state, f protocol.Frame) error {
	if !st.authed {
		return errors.New("char: not authenticated")
	}
	req, err := protocol.DecodeCHDeleteChar3Reserved(f.Body)
	if err != nil {
		return err
	}
	ctx, span := dbTracer.Start(ctx, "db.char.load", traceLinkOptions(st.traceParent)...)
	ch, err := s.Characters.ByID(ctx, req.CID)
	span.End()
	if err != nil || ch.AccountID != st.accountID {
		return sendDeleteReserveAck(sess, req.CID, deleteReserveNotFound, 0)
	}
	if ch.DeleteDate > 0 {
		return sendDeleteReserveAck(sess, req.CID, deleteReserveQueued, 0)
	}
	when := uint32(time.Now().Unix()) + charDeleteDelaySeconds //nolint:gosec // unix timestamp
	if err := s.Characters.MarkDeleted(ctx, ch.CharID, when); err != nil {
		return err
	}
	return sendDeleteReserveAck(sess, req.CID, deleteReserveOK, charDeleteDelaySeconds)
}

// handleDeleteAccept is CH_DELETE_CHAR3 (0x0829): validates the 6-byte YYMMDD
// birthdate key, marks the character deleted, re-sends the char list on success
// (chclif_char_delete2_accept_ack, src/char/char_clif.cpp:557-561), and answers
// 0x082A.
func (s *Server) handleDeleteAccept(ctx context.Context, sess *gonet.Session, st *state, f protocol.Frame) error {
	if !st.authed {
		return errors.New("char: not authenticated")
	}
	req, err := protocol.DecodeCHDeleteChar3(f.Body)
	if err != nil {
		return err
	}
	ctx, span := dbTracer.Start(ctx, "db.char.load", traceLinkOptions(st.traceParent)...)
	ch, err := s.Characters.ByID(ctx, req.CID)
	span.End()
	if err != nil || ch.AccountID != st.accountID {
		return sendDeleteAcceptAck(sess, req.CID, deleteAcceptNotFound)
	}
	acc, err := s.Accounts.ByID(ctx, st.accountID)
	if err != nil {
		return err
	}
	if !deleteKeyMatches(deleteByBirthdate, formatBirthdateKey(req.Birthdate), acc) {
		return sendDeleteAcceptAck(sess, req.CID, deleteAcceptWrongKey)
	}
	if err := s.Characters.MarkDeleted(ctx, ch.CharID, uint32(time.Now().Unix())); err != nil { //nolint:gosec // unix timestamp
		return err
	}
	s.log().Info("character deleted", "account", st.accountID, "char", ch.CharID)
	if err := s.sendCharList(ctx, sess, st); err != nil {
		return err
	}
	return sendDeleteAcceptAck(sess, req.CID, deleteAcceptOK)
}

// handleDeleteCancel is CH_DELETE_CHAR3_CANCEL (0x082B): clears delete_date
// and answers 0x082C.
func (s *Server) handleDeleteCancel(ctx context.Context, sess *gonet.Session, st *state, f protocol.Frame) error {
	if !st.authed {
		return errors.New("char: not authenticated")
	}
	req, err := protocol.DecodeCHDeleteChar3Cancel(f.Body)
	if err != nil {
		return err
	}
	ctx, span := dbTracer.Start(ctx, "db.char.load", traceLinkOptions(st.traceParent)...)
	ch, err := s.Characters.ByID(ctx, req.CID)
	span.End()
	if err != nil || ch.AccountID != st.accountID {
		return sendDeleteCancelAck(sess, req.CID, deleteCancelNotFound)
	}
	if err := s.Characters.MarkDeleted(ctx, ch.CharID, 0); err != nil {
		return err
	}
	return sendDeleteCancelAck(sess, req.CID, deleteCancelOK)
}

// formatBirthdateKey converts CH_DELETE_CHAR3's 6-byte "YYMMDD" field into the
// "YY-MM-DD" form chclif_delchar_check compares against sd->birthdate+2.
func formatBirthdateKey(raw string) string {
	if len(raw) != 6 {
		return ""
	}
	return raw[0:2] + "-" + raw[2:4] + "-" + raw[4:6]
}

func sendDeleteReserveAck(sess *gonet.Session, cid uint32, result int32, date uint32) error {
	pkt, err := (protocol.HCDeleteChar3Reserved{CID: cid, Result: result, Date: date}).Encode()
	if err != nil {
		return err
	}
	return sess.Send(pkt)
}

func sendDeleteAcceptAck(sess *gonet.Session, cid uint32, result int32) error {
	pkt, err := (protocol.HCDeleteChar3{CID: cid, Result: result}).Encode()
	if err != nil {
		return err
	}
	return sess.Send(pkt)
}

func sendDeleteCancelAck(sess *gonet.Session, cid uint32, result int32) error {
	pkt, err := (protocol.HCDeleteChar3Cancel{CID: cid, Result: result}).Encode()
	if err != nil {
		return err
	}
	return sess.Send(pkt)
}

// Rename result codes from char_rename_char_sql (src/char/char.cpp:1267-1309).
const (
	renameOK        uint32 = 0
	renameFailed    uint32 = 3
	renameNameTaken uint32 = 4
	renameInvalid   uint32 = 8
)

// handleReqIsValidName answers CH_REQ_IS_VALID_CHARNAME (0x028D) with
// HC_ACK_IS_VALID_CHARNAME (0x028E).
func (s *Server) handleReqIsValidName(ctx context.Context, sess *gonet.Session, st *state, f protocol.Frame) error {
	if !st.authed {
		return errors.New("char: not authenticated")
	}
	req, err := protocol.DecodeCHReqIsValidName(f.Body)
	if err != nil {
		return err
	}
	if req.AID != st.accountID {
		return errors.New("char: account id mismatch")
	}
	ch, err := s.Characters.ByID(ctx, req.CID)
	if err != nil || ch.AccountID != st.accountID {
		return nil
	}
	name := strings.TrimSpace(req.NewName)
	var valid uint16 = 1
	if !validName(name) {
		valid = 0
	} else {
		taken, err := s.Characters.NameTaken(ctx, name)
		if err != nil {
			return err
		}
		if taken {
			valid = 0
		}
	}
	return sendIsValidNameAck(sess, valid)
}

// handleReqChangeName answers CH_REQ_CHANGE_CHARNAME (0x08FC) with
// HC_ACK_CHANGE_CHARNAME (0x08FD) and resends the character list on success.
func (s *Server) handleReqChangeName(ctx context.Context, sess *gonet.Session, st *state, f protocol.Frame) error {
	if !st.authed {
		return errors.New("char: not authenticated")
	}
	req, err := protocol.DecodeCHReqChangeName(f.Body)
	if err != nil {
		return err
	}
	ch, err := s.Characters.ByID(ctx, req.CID)
	if err != nil || ch.AccountID != st.accountID {
		return nil
	}
	name := strings.TrimSpace(req.NewName)
	if name == ch.Name {
		if err := sendChangeNameAck(sess, renameOK); err != nil {
			return err
		}
		return s.sendCharList(ctx, sess, st)
	}
	if !validName(name) {
		return sendChangeNameAck(sess, renameInvalid)
	}
	taken, err := s.Characters.NameTaken(ctx, name)
	if err != nil {
		return err
	}
	if taken {
		return sendChangeNameAck(sess, renameNameTaken)
	}
	if err := s.Characters.Rename(ctx, ch.CharID, name); err != nil {
		return sendChangeNameAck(sess, renameFailed)
	}
	s.log().Info("character renamed", "account", st.accountID, "char", ch.CharID, "name", name)
	if err := sendChangeNameAck(sess, renameOK); err != nil {
		return err
	}
	return s.sendCharList(ctx, sess, st)
}

// handleReqChangeSlot answers CH_REQ_CHANGE_CHARACTER_SLOT (0x08D4) with
// HC_ACK_CHANGE_CHARACTER_SLOT (0x0B70) and resends the character list on
// success (chclif_parse_moveCharSlot, src/char/char_clif.cpp:72-144).
func (s *Server) handleReqChangeSlot(ctx context.Context, sess *gonet.Session, st *state, f protocol.Frame) error {
	if !st.authed {
		return errors.New("char: not authenticated")
	}
	req, err := protocol.DecodeCHReqChangeSlot(f.Body)
	if err != nil {
		return err
	}
	slots := s.charSlots(st)
	if req.From >= MaxChars || req.To >= MaxChars || uint8(req.To) >= slots {
		return sendChangeSlotAck(sess, 1, 0)
	}
	fromChar, err := s.Characters.BySlot(ctx, st.accountID, uint8(req.From))
	if err != nil {
		return sendChangeSlotAck(sess, 1, 0)
	}
	var swapID uint32
	if target, err := s.Characters.BySlot(ctx, st.accountID, uint8(req.To)); err == nil {
		swapID = target.CharID
	}
	if err := s.Characters.MoveSlot(ctx, fromChar.CharID, uint8(req.From), uint8(req.To), swapID); err != nil {
		return sendChangeSlotAck(sess, 1, 0)
	}
	if err := sendChangeSlotAck(sess, 0, 0); err != nil {
		return err
	}
	return s.sendCharList(ctx, sess, st)
}

// handleSelectAccessibleMap handles CH_SELECT_ACCESSIBLE_MAPNAME (0x0841).
// No fallback map list is configured yet, so requests are refused cleanly
// matching chclif_parse_select_accessible_map (src/char/char_clif.cpp:992-995).
func (s *Server) handleSelectAccessibleMap(ctx context.Context, sess *gonet.Session, st *state, f protocol.Frame) error {
	if !st.authed {
		return errors.New("char: not authenticated")
	}
	if _, err := protocol.DecodeCHSelectAccessibleMap(f.Body); err != nil {
		return err
	}
	_ = ctx
	return s.refuseEnter(sess)
}

func sendIsValidNameAck(sess *gonet.Session, result uint16) error {
	pkt, err := (protocol.HCAckIsValidName{Result: result}).Encode()
	if err != nil {
		return err
	}
	return sess.Send(pkt)
}

func sendChangeNameAck(sess *gonet.Session, result uint32) error {
	pkt, err := (protocol.HCAckChangeName{Result: result}).Encode()
	if err != nil {
		return err
	}
	return sess.Send(pkt)
}

func sendChangeSlotAck(sess *gonet.Session, reason, moves uint16) error {
	pkt, err := (protocol.HCAckChangeSlot{Reason: reason, Moves: moves}).Encode()
	if err != nil {
		return err
	}
	return sess.Send(pkt)
}

// Refusal codes for HC_REFUSE_MAKECHAR.
const (
	refuseMakeNameTaken = 0x00
	refuseMakeNoSlot    = 0x03
	refuseMakeDenied    = 0xFF
)

// Refusal codes for HC_REFUSE_DELETECHAR.
const (
	refuseDeleteWrongKey    = 0x00
	refuseDeleteInvalidSlot = 0x01
)

func (s *Server) refuseEnter(sess *gonet.Session) error {
	pkt, err := protocol.HCRefuseEnter{Error: 0}.Encode()
	if err != nil {
		return err
	}
	return sess.Send(pkt)
}

func (s *Server) refuseMake(sess *gonet.Session, code uint8) error {
	pkt, err := protocol.HCRefuseMakeChar{Error: code}.Encode()
	if err != nil {
		return err
	}
	return sess.Send(pkt)
}

func (s *Server) refuseDelete(sess *gonet.Session, code uint8) error {
	pkt, err := protocol.HCRefuseDelete{Error: code}.Encode()
	if err != nil {
		return err
	}
	return sess.Send(pkt)
}

// deleteOption is the mode the server is configured with. Zero means the
// birthdate, which is the fork's default at this PACKETVER.
func (s *Server) deleteOption() uint8 {
	if s.DeleteOption == deleteByEmail {
		return deleteByEmail
	}
	return deleteByBirthdate
}

// charSlots is the number of slots an account may use. The account row
// decides, capped to the slots the client supports; a row without a value
// gets the default.
func (s *Server) charSlots(st *state) uint8 {
	if st.account.CharacterSlots > 0 && st.account.CharacterSlots <= MaxChars {
		return st.account.CharacterSlots
	}
	if s.CharSlots > 0 && s.CharSlots <= MaxChars {
		return s.CharSlots
	}
	return MinChars
}

// validName applies the character name rules of the fork: at least
// NameMinLength characters, no control characters, no channel symbol, and
// none of the forbidden symbols.
func validName(name string) bool {
	if len(name) < NameMinLength {
		return false
	}
	if len(name) > protocol.CharacterNameField-1 {
		return false
	}
	if strings.HasPrefix(name, "#") {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
		// char_name_option 2 forbids these symbols.
		if r == '@' || r == '#' {
			return false
		}
	}
	return true
}

// deleteKeyMatches checks the key the client sent against the account's
// e-mail address or birthdate, the way rAthena's chclif_delchar_check does.
//
// rAthena picks one of the two by the server's char_del_option: 1 is the
// e-mail, 2 is the birthdate. The birthdate key is the stored YYYY-MM-DD
// with the century cut off, dashes kept: YY-MM-DD.
func deleteKeyMatches(option uint8, key string, acc persistence.Account) bool {
	if key == "" {
		return false
	}
	switch option {
	case deleteByEmail:
		return acc.Email != "" && strings.EqualFold(key, acc.Email)
	case deleteByBirthdate:
		if !acc.Birthdate.Valid {
			// An account without a birthdate cannot be deleted by one.
			return false
		}
		stored := acc.Birthdate.Time.Format("2006-01-02")
		if len(stored) < 10 {
			return false
		}
		// rAthena compares against birthdate+2: the YYMMDD tail of the
		// stored YYYY-MM-DD, keeping the dashes.
		return key == stored[2:]
	default:
		return false
	}
}

// sexLetter maps the sex number the client sends to the letter the table
// stores.
func sexLetter(sex uint8) string {
	if sex == 0 {
		return "F"
	}
	return "M"
}

// accountIDBytes is the raw account id rAthena echoes to the client.
func accountIDBytes(accountID uint32) []byte { //nolint:gosec // the id is written as four bytes
	out := make([]byte, 4)
	out[0] = byte(accountID)       //nolint:gosec // the id is written as four bytes
	out[1] = byte(accountID >> 8)  //nolint:gosec // the id is written as four bytes
	out[2] = byte(accountID >> 16) //nolint:gosec // the id is written as four bytes
	out[3] = byte(accountID >> 24)
	return out
}

// characterInfo maps a stored character to the client's CHARACTER_INFO.
func characterInfo(c persistence.Character) protocol.CharacterInfo { //nolint:gosec // the wire fields are narrower than the stored values
	return protocol.CharacterInfo{
		ID:        c.CharID,
		Exp:       int64(c.BaseExp), //nolint:gosec // the experience fits an int64
		Money:     int32(c.Zeny),    //nolint:gosec // the zeny fits an int32
		JobExp:    int64(c.JobExp),  //nolint:gosec // the experience fits an int64
		JobLevel:  int32(c.JobLevel),
		JobPoint:  0,
		HP:        int64(c.HP),
		MaxHP:     int64(c.MaxHP),
		SP:        int64(c.SP),
		MaxSP:     int64(c.MaxSP),
		Speed:     150,
		Job:       int16(c.Class),     //nolint:gosec // the class id fits
		Head:      int16(c.Hair),      //nolint:gosec // the hair index fits
		Body:      int16(c.Body),      //nolint:gosec // the body type fits
		Weapon:    int16(c.Weapon),    //nolint:gosec // the weapon id fits
		Level:     int16(c.BaseLevel), //nolint:gosec // the level fits
		SPPoint:   0,
		Name:      c.Name,
		Str:       uint8(c.Str), //nolint:gosec // a stat fits a byte
		Agi:       uint8(c.Agi), //nolint:gosec // a stat fits a byte
		Vit:       uint8(c.Vit), //nolint:gosec // a stat fits a byte
		Int:       uint8(c.Int), //nolint:gosec // a stat fits a byte
		Dex:       uint8(c.Dex), //nolint:gosec // a stat fits a byte
		Luk:       uint8(c.Luk), //nolint:gosec // a stat fits a byte
		Slot:      c.Slot,
		HairColor: uint8(c.HairColor), //nolint:gosec // the hair colour is an index
		MapName:   c.SaveMap,
		Sex:       sexNumber(c.Sex),
	}
}

// sexNumber maps the stored sex to the number the client expects: SEX_FEMALE
// is 0 and SEX_MALE is 1 in e_sex.
func sexNumber(sex string) uint8 {
	if sex == "F" {
		return 0
	}
	return 1
}

func (s *Server) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}
