// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package fakebroker

import (
	"encoding/base64"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/google/uuid"
)

// userCodeAlphabet is Crockford base32 without its vowels (specs/session-v1.md
// "Model"): 30 characters, so a code can't spell a word.
const userCodeAlphabet = "0123456789BCDFGHJKMNPQRSTVWXYZ"

// ids makes ids, codes and tokens from one source of randomness, so a test that
// passes a seeded reader gets the same ones each run.
type ids struct {
	random io.Reader
	mu     sync.Mutex
}

// bytes returns n random bytes. A source that can't supply them (crypto/rand
// always can) is a programming error, and there is no safe way to carry on.
func (g *ids) bytes(n int) []byte {
	g.mu.Lock()
	defer g.mu.Unlock()
	b := make([]byte, n)
	if _, err := io.ReadFull(g.random, b); err != nil {
		panic(fmt.Sprintf("fakebroker: read randomness: %v", err))
	}
	return b
}

// uuid returns a UUIDv4.
func (g *ids) uuid() uuid.UUID {
	id := uuid.UUID(g.bytes(16))
	id[6] = id[6]&0x0f | 0x40 // version 4
	id[8] = id[8]&0x3f | 0x80 // RFC 9562 variant
	return id
}

// secret returns 256 random bits as text: a device code or a token.
func (g *ids) secret() string {
	return base64.RawURLEncoding.EncodeToString(g.bytes(32))
}

// pick returns a uniform number in [0, n), for n up to 256.
func (g *ids) pick(n int) int {
	limit := 256 - 256%n // above it, the low numbers would come up more often
	for {
		if v := int(g.bytes(1)[0]); v < limit {
			return v % n
		}
	}
}

// userCode returns a code in its shown form, XXXX-XXXX.
func (g *ids) userCode() string {
	var b strings.Builder
	for i := range 8 {
		if i == 4 {
			b.WriteByte('-')
		}
		b.WriteByte(userCodeAlphabet[g.pick(len(userCodeAlphabet))])
	}
	return b.String()
}

// number returns two digits, 10 to 99, that aren't taken. With every number
// taken it repeats one.
func (g *ids) number(taken map[string]bool) string {
	var free []string
	for n := 10; n <= 99; n++ {
		if s := strconv.Itoa(n); !taken[s] {
			free = append(free, s)
		}
	}
	if len(free) == 0 {
		return strconv.Itoa(10 + g.pick(90))
	}
	return free[g.pick(len(free))]
}

// choices are the three numbers a push offers, in order: number and two others
// drawn at random. They are drawn once, with the ask, so every look at it offers
// the same ones.
func (g *ids) choices(number string) []string {
	taken := map[string]bool{number: true}
	choices := []string{number}
	for range 2 {
		n := g.number(taken)
		taken[n] = true
		choices = append(choices, n)
	}
	slices.Sort(choices)
	return choices
}

// normalizeUserCode reads a code as a person types it: any case, with or without
// the hyphen, and Crockford's look-alikes (O for 0, I and L for 1).
func normalizeUserCode(s string) string {
	s = strings.NewReplacer("-", "", " ", "", "O", "0", "I", "1", "L", "1").Replace(strings.ToUpper(s))
	if len(s) != 8 {
		return s
	}
	return s[:4] + "-" + s[4:]
}
