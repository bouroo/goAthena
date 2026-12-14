package world

import (
	"context"
	"errors"

	gonet "github.com/bouroo/goAthena/internal/net"
	"github.com/bouroo/goAthena/internal/persistence"
	"github.com/bouroo/goAthena/internal/protocol"
)

// This file is the map role's M8 half: the eight client packets the dialog,
// the kafra window and the warp turn into shard calls, plus the pc_cant_act
// gate that refuses movement and attacks while a dialog is open.
//
// clif_parse_WalkToXY and clif_parse_ActionRequestSub both start with
// pc_cant_act (src/map/pc.hpp:1173): `sd->npc_id || sd->chatID ||` the storage
// and trade flags. v1 has no chat, so an open dialog is the whole gate.

// dialogOpen reports whether the player has an NPC conversation running. The
// role's own copy is the shard's, so this asks it rather than tracking a second
// flag that could drift.
func (s *Server) dialogOpen(st *state) bool {
	if st.shard == nil {
		return false
	}
	return st.shard.HasDialog(st.accountID)
}

// blockAction refuses a packet the fork drops behind pc_cant_act. Attacking and
// walking answer nothing at all; the client just does not move.
func (s *Server) blockAction(st *state) bool { return s.dialogOpen(st) }

// handleContact is CZ_CONTACTNPC: the player clicked an NPC.
func (s *Server) handleContact(_ context.Context, _ *gonet.Session, st *state, f protocol.Frame) error {
	if !st.authed || st.shard == nil {
		return nil
	}
	c, err := protocol.DecodeCZContactNPC(f.Body)
	if err != nil {
		return err
	}
	st.shard.Talk(st.accountID, c.ID)
	return nil
}

// handleNext is CZ_NEXT_DIALOG: the 'next' button.
func (s *Server) handleNext(_ context.Context, _ *gonet.Session, st *state, f protocol.Frame) error {
	if !st.authed || st.shard == nil {
		return nil
	}
	n, err := protocol.DecodeCZNPCID(f.Body)
	if err != nil {
		return err
	}
	st.shard.NextDialog(st.accountID, n.NPCID)
	return nil
}

// handleSelect is CZ_SELECT_MENU: one menu entry, 1-based, 0xFF cancel.
func (s *Server) handleSelect(_ context.Context, _ *gonet.Session, st *state, f protocol.Frame) error {
	if !st.authed || st.shard == nil {
		return nil
	}
	m, err := protocol.DecodeCZSelectMenu(f.Body)
	if err != nil {
		return err
	}
	st.shard.SelectMenu(st.accountID, m.NPCID, m.Choice)
	return nil
}

// handleInput is CZ_INPUT_EDITDLG: the number typed into `input @n`.
func (s *Server) handleInput(_ context.Context, _ *gonet.Session, st *state, f protocol.Frame) error {
	if !st.authed || st.shard == nil {
		return nil
	}
	in, err := protocol.DecodeCZInputEditDlg(f.Body)
	if err != nil {
		return err
	}
	st.shard.InputValue(st.accountID, in.NPCID, in.Value)
	return nil
}

// handleCloseDialog is CZ_CLOSE_DIALOG: the dialog's close button.
func (s *Server) handleCloseDialog(_ context.Context, _ *gonet.Session, st *state, f protocol.Frame) error {
	if !st.authed || st.shard == nil {
		return nil
	}
	c, err := protocol.DecodeCZNPCID(f.Body)
	if err != nil {
		return err
	}
	st.shard.CloseDialog(st.accountID, c.NPCID)
	return nil
}

// handleCloseStorage is CZ_CLOSE_STORE (2 bytes, no body): the client closed
// the kafra window, which the fork answers by ending the open script.
func (s *Server) handleCloseStorage(_ context.Context, _ *gonet.Session, st *state, _ protocol.Frame) error {
	if !st.authed || st.shard == nil {
		return nil
	}
	st.shard.CloseStorage(st.accountID)
	return nil
}

// handleMoveToStorage is CZ_MOVE_ITEM_FROM_BODY_TO_STORE.
func (s *Server) handleMoveToStorage(_ context.Context, _ *gonet.Session, st *state, f protocol.Frame) error {
	if !st.authed || st.shard == nil {
		return nil
	}
	m, err := protocol.DecodeCZStorageMove(f.Body)
	if err != nil {
		return err
	}
	st.shard.MoveToStorage(st.accountID, m.Index, m.Amount, s.storageStore(st.accountID))
	return nil
}

// handleMoveFromStorage is CZ_MOVE_ITEM_FROM_STORE_TO_BODY.
func (s *Server) handleMoveFromStorage(_ context.Context, _ *gonet.Session, st *state, f protocol.Frame) error {
	if !st.authed || st.shard == nil {
		return nil
	}
	m, err := protocol.DecodeCZStorageMove(f.Body)
	if err != nil {
		return err
	}
	st.shard.MoveFromStorage(st.accountID, m.Index, m.Amount, s.storageStore(st.accountID))
	return nil
}

// storageStore builds the closures the shard writes kafra rows through. It
// folds the account and the context in, so the shard never sees a repository.
func (s *Server) storageStore(accountID uint32) storageStore {
	ctx := s.context()
	return storageStore{
		insert: func(it persistence.Item) (uint32, error) {
			if s.Storage == nil {
				return 0, errors.New("world: no storage repository configured")
			}
			return s.Storage.InsertStorage(ctx, accountID, it)
		},
		insertInventory: func(it persistence.Item) (uint32, error) {
			if s.Inventory == nil {
				return 0, errors.New("world: no inventory repository configured")
			}
			return s.Inventory.InsertInventory(ctx, it.OwnerID, it)
		},
		update: func(id uint32, amount uint16, storage bool) error {
			table := "inventory"
			if storage {
				table = "storage"
			}
			if s.Storage == nil {
				return errors.New("world: no storage repository configured")
			}
			return s.Storage.UpdateAmount(ctx, table, id, amount)
		},
		remove: func(id uint32, storage bool) error {
			table := "inventory"
			if storage {
				table = "storage"
			}
			if s.Storage == nil {
				return errors.New("world: no storage repository configured")
			}
			return s.Storage.Delete(ctx, table, id)
		},
	}
}
