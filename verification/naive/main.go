package main

import (
	"fmt"
	"os"
)

// NaiveGate is the intentionally vulnerable reference model described by the
// task prompt. It exists only to reproduce the failure classes with a real
// executable; the production gate is implemented in package task.
type NaiveGate struct {
	currentGeneration uint64
	seq               uint64
	revoked           map[string]bool
	earlyCache        map[string][]byte
	cacheByLastPacket []byte
}

type naiveCookie struct {
	Address    string
	Generation uint64
	Value      string
}

func newNaiveGate() *NaiveGate {
	return &NaiveGate{
		currentGeneration: 1,
		revoked:           make(map[string]bool),
		earlyCache:        make(map[string][]byte),
	}
}

func (g *NaiveGate) issue(address string) naiveCookie {
	// Flaw 4: revocation is recorded but never checked during issuance.
	g.seq++
	cookie := naiveCookie{
		Address:    address,
		Generation: g.currentGeneration,
		Value:      fmt.Sprintf("%s#%d#%d", address, g.currentGeneration, g.seq),
	}
	return cookie
}

func (g *NaiveGate) rotate() { g.currentGeneration++ }

func (g *NaiveGate) revoke(address string) { g.revoked[address] = true }

func (g *NaiveGate) accept(connID, requestAddress string, cookie naiveCookie, data []byte) bool {
	if cookie.Value == "" {
		return false
	}
	// Flaw 1a: the cookie's bound address and the connection address are not
	// compared. Flaw 2a: generation windows and revocation are not checked.
	copied := append([]byte(nil), data...)
	g.earlyCache[connID] = copied
	g.cacheByLastPacket = append([]byte(nil), copied...)
	return true
}

func (g *NaiveGate) appReadBeforeHandshake(connID string) []byte {
	// The naive integration exposes the cached early payload immediately.
	return g.earlyCache[connID]
}

func (g *NaiveGate) handshakeFailed(connID string) {
	// Flaw 1b: failure only marks the attempt; the cache is not destroyed.
	_ = connID
}

func (g *NaiveGate) nextConnectionReceives() []byte {
	// Flaw 1c: a shared/address-level cache survives the failed connection.
	return g.cacheByLastPacket
}

func main() {
	g := newNaiveGate()
	sourceCookie := g.issue("198.51.100.10")
	secret := []byte("EARLY-DATA-FROM-SOURCE-ADDRESS")

	crossAccepted := g.accept("conn-replay", "203.0.113.20", sourceCookie, secret)
	earlyRead := g.appReadBeforeHandshake("conn-replay")
	g.handshakeFailed("conn-replay")
	nextData := g.nextConnectionReceives()

	g.rotate()
	g.rotate()
	oldGenerationAccepted := g.accept("conn-old-generation", "198.51.100.10", sourceCookie, []byte("old-generation"))

	g.revoke("198.51.100.10")
	newCookieAfterRevocation := g.issue("198.51.100.10")

	results := []struct {
		name   string
		ok     bool
		detail string
	}{
		{"cross-address credential accepted", crossAccepted, "cookie bound to source was accepted on another address"},
		{"early bytes readable before handshake", string(earlyRead) == string(secret), fmt.Sprintf("app read %d bytes", len(earlyRead))},
		{"failed connection cache survives", string(nextData) == string(secret), fmt.Sprintf("next connection received %d stale bytes", len(nextData))},
		{"old generation accepted outside overlap", oldGenerationAccepted, "generation 1 accepted after current generation 3"},
		{"revoked address still issues cookies", newCookieAfterRevocation.Value != "", "IssueCookie returned " + newCookieAfterRevocation.Value},
	}

	reproduced := 0
	fmt.Println("== naive vulnerable model reproduction ==")
	for _, result := range results {
		status := "REPRODUCED"
		if !result.ok {
			status = "not-reproduced"
		} else {
			reproduced++
		}
		fmt.Printf("[%s] %-42s %s\n", status, result.name, result.detail)
	}
	fmt.Printf("reproduced_flaws=%d/%d\n", reproduced, len(results))
	if reproduced != len(results) {
		fmt.Fprintln(os.Stderr, "naive reproduction did not exercise all failure classes")
		os.Exit(1)
	}
	fmt.Println("NAIVE_PHENOMENA_REPRODUCED: use acceptance binary to verify the production gate rejects the same attacks")
}
