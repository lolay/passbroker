// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package fakebroker

import (
	json "encoding/json/v2"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func FuzzOpenProof(f *testing.F) {
	f.Add("")
	f.Add("a.b.c")
	f.Add("eyJ0eXAiOiJkcG9wK2p3dCIsImFsZyI6IkVTMjU2IiwiandrIjp7fX0.e30.AA")
	f.Add("eyJ0eXAiOiJkcG9wK2p3dCIsImFsZyI6IkVTMjU2IiwiandrIjpudWxsfQ.bnVsbA.AA")
	f.Fuzz(func(t *testing.T, proof string) {
		jkt, _, err := openProof(proof) // never panics
		if err == nil {
			require.Len(t, jkt, 43)
		} else {
			require.Empty(t, jkt)
		}
	})
}

func FuzzDecodeObject(f *testing.F) {
	f.Add([]byte(`{"a":1,"A":[{}],"b":null}`))
	f.Add([]byte(`{"a":1,"a":2}`))
	f.Add([]byte(`null`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		members, err := decodeObject(raw) // never panics
		if err != nil {
			return
		}
		again, err := json.Marshal(members)
		require.NoError(t, err)
		reread, err := decodeObject(again)
		require.NoError(t, err)
		require.Len(t, reread, len(members))
	})
}

func FuzzSplitMethod(f *testing.F) {
	f.Add("")
	f.Add("K7QX-9P2M:approve")
	f.Add("a:b:cancel")
	f.Add(":")
	f.Fuzz(func(t *testing.T, segment string) {
		id, method, ok := splitMethod(segment) // never panics
		if !ok {
			require.NotContains(t, segment, ":")
			require.Equal(t, segment, id)
			require.Empty(t, method)
			return
		}
		require.Equal(t, segment, id+":"+method)
		require.NotContains(t, method, ":", "split at the last colon")
	})
}

func TestNormalizeUserCode(t *testing.T) {
	t.Parallel()
	for typed, want := range map[string]string{
		"K7QX-9P2M": "K7QX-9P2M", "k7qx9p2m": "K7QX-9P2M", " k7qx 9p2m ": "K7QX-9P2M", "o1Li-0000": "0111-0000", "short": "SH0RT",
	} {
		require.Equal(t, want, normalizeUserCode(typed), typed)
	}
}

func TestNumber_NeverRepeatsAnOpenOne(t *testing.T) {
	t.Parallel()
	b, err := New(Options{})
	require.NoError(t, err)
	taken := map[string]bool{}
	for range 90 {
		n := b.ids.number(taken)
		require.False(t, taken[n], n)
		require.Regexp(t, `^[1-9][0-9]$`, n)
		taken[n] = true
	}
	require.Regexp(t, `^[1-9][0-9]$`, b.ids.number(taken), "with all taken, any")
}

func TestProofVerifier_ForgetsOldIDs(t *testing.T) {
	t.Parallel()
	now := time.Unix(0, 0)
	v := &proofVerifier{seen: map[digest]time.Time{}}
	require.True(t, v.firstUse("k", "a", now))
	require.False(t, v.firstUse("k", "a", now.Add(2*proofWindow)))
	require.True(t, v.firstUse("k", "b", now.Add(4*proofWindow)))
	require.Len(t, v.seen, 1)
}

func TestSystemClock(t *testing.T) {
	t.Parallel()
	fired, stop := SystemClock{}.After(0)
	defer stop()
	<-fired
	require.WithinDuration(t, time.Now(), SystemClock{}.Now(), time.Minute)
}
