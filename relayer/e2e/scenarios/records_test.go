package scenarios

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/bridge/relayer/e2e/harness"
	"github.com/CreditsCommunity/bridge/relayer/internal/contracts"
	"github.com/CreditsCommunity/bridge/relayer/internal/units"
)

type custodyContract = contracts.Custody

// prunedCustody has recorded the ids below next and keeps the last 256 of them.
type prunedCustody struct {
	custodyContract
	next uint64
	err  error
}

func (c prunedCustody) NextWithdrawalID(context.Context) (uint64, error) { return c.next, c.err }

func (c prunedCustody) Withdrawal(_ context.Context, id uint64) (contracts.Withdrawal, bool, error) {
	if c.err != nil || id >= c.next || id+256 < c.next {
		return contracts.Withdrawal{}, false, c.err
	}
	return contracts.Withdrawal{ID: id}, true, nil
}

// Run 51942309721: 400 withdrawals in a wave, all recorded, 71 read as missing because Custody keeps no record of them.
func TestAWithdrawalOlderThanCustodysRecordsIsRecorded(t *testing.T) {
	s := &stress{e: &harness.Env{}}
	s.e.Ten.Custody = prunedCustody{next: 400}
	for _, c := range []struct {
		id             uint64
		kept, recorded bool
	}{{0, false, true}, {143, false, true}, {144, true, true}, {399, true, true}, {400, false, false}} {
		w, kept, recorded, err := s.withdrawn(context.Background(), c.id)
		if err != nil || kept != c.kept || recorded != c.recorded || kept && w.ID != c.id {
			t.Error(c.id, w.ID, kept, recorded, err)
		}
	}
	s.e.Ten.Custody = prunedCustody{err: errors.New("node unreachable")}
	if _, _, _, err := s.withdrawn(context.Background(), 1); err == nil {
		t.Error("a failed read is one")
	}
}

type mintRecords = contracts.Mint

// oldMint keeps the last 256 records, as Mint does, and every order: conversion and net are the order's.
type oldMint struct {
	mintRecords
	minted          uint64
	net, conversion units.CsUSDC
}

func (m oldMint) MintRecord(_ context.Context, id uint64) (contracts.MintRecord, error) {
	switch {
	case id >= m.minted:
		return contracts.MintRecord{ID: id}, nil
	case id+256 < m.minted:
		return contracts.MintRecord{ID: id, Status: 2}, nil
	}
	return contracts.MintRecord{ID: id, Status: 1}, nil
}

func (m oldMint) Order(context.Context, uint64) (contracts.OrderRecord, bool, error) {
	return contracts.OrderRecord{Net: m.net, Conversion: m.conversion}, true, nil
}

// More deposits and withdrawals than Mint and Custody keep records of: every one of them reads as there.
func TestServedReadsNoEvictedRecordAsMissing(t *testing.T) {
	s := &stress{e: &harness.Env{}}
	s.e.Ten.Mint, s.e.Ten.Custody = oldMint{minted: 300}, prunedCustody{next: 300}
	var fresh, leaving []*customer
	for id := range uint64(300) {
		fresh = append(fresh, &customer{deposit: harness.Deposited{ID: id}})
		leaving = append(leaving, &customer{burn: id})
	}
	seen := 0
	for _, h := range s.hops(context.Background(), fresh, leaving) {
		if h.name != "minted" && h.name != "recorded" {
			continue
		}
		seen++
		for i, c := range h.left {
			if ok, err := h.done(c); !ok || err != nil {
				t.Fatal(h.name, i, ok, err)
			}
		}
	}
	if seen != 2 {
		t.Fatal(seen)
	}
}

type tokenBalance struct {
	contracts.Token
	held units.CsUSDC
}

func (t tokenBalance) BalanceOf(context.Context, [32]byte) (units.CsUSDC, error) { return t.held, nil }

type claimSlots struct{ contracts.Exchange }

func (claimSlots) ClaimSlots(context.Context) (uint64, uint64, error) { return 768, 1024, nil }

// A conversion that bought nothing comes back to the wallet in csUSDC: no CS will follow, however long one waits.
func TestAConversionThatCameBackIsAFailureAtOnce(t *testing.T) {
	s := &stress{e: &harness.Env{}}
	c := &customer{name: "customer 7", wallet: harness.TestWallet("customer 7"), deposit: harness.Deposited{ID: 3}}
	s.e.Ten.Mint = oldMint{net: 9_000_000, conversion: 180_000}
	s.e.Ten.Exchange = claimSlots{}
	s.e.Ten.Token = tokenBalance{held: 9_000_000}
	if err := s.conversionBack(context.Background(), c); err != nil {
		t.Fatal("still with Exchange", err)
	}
	s.e.Ten.Token = tokenBalance{held: 9_180_000}
	err := s.conversionBack(context.Background(), c)
	var final finalError
	if !errors.As(err, &final) {
		t.Fatal("not final:", err)
	}
	for _, want := range []string{"deposit 3", "no CS", "0.18", "9.18", "claims 768 of 1024"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("no %q in %v", want, err)
		}
	}
	s.e.Ten.Mint = oldMint{net: 9_180_000}
	if err := s.conversionBack(context.Background(), c); err != nil {
		t.Fatal("an order with no conversion owes no CS", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	got := until(ctx, time.Now().Add(time.Hour), "delivered", func() (bool, error) { return false, finalError{err} })
	if !errors.As(got, &final) || ctx.Err() != nil {
		t.Fatal("until waits on a final failure", got)
	}
}
