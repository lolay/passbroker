// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package fakebroker

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json/jsontext"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	// proofAlg is the only signature algorithm a proof may use
	// (specs/session-v1.md "Session credential").
	proofAlg = "ES256"

	// proofWindow is how far a proof's iat may be from the broker's clock, either
	// way (specs/session-v1.md "Proofs").
	proofWindow = 60 * time.Second

	// nonceLife is how often the server nonce changes. The one before is still
	// good, so a client is never refused for a nonce it was just given.
	nonceLife = 5 * time.Minute

	maxProofBytes = 8 << 10
	maxJTIBytes   = 256
)

// strictBase64 is base64url without padding that refuses non-zero trailing bits,
// so each value has one spelling.
var strictBase64 = base64.RawURLEncoding.Strict()

// proofError says why a DPoP proof was refused. Its text goes to the client: it
// names the check, never a value the client sent.
type proofError struct {
	reason   string
	useNonce bool // the proof is good but lacks the server's current nonce
}

func (e *proofError) Error() string { return e.reason }

// proofVerifier checks DPoP proofs (RFC 9449 §4.3) and remembers their ids.
type proofVerifier struct {
	now         func() time.Time
	seen        map[digest]time.Time // key and jti, until when to keep
	pruneAt     time.Time
	nonceSecret []byte // empty when no nonce is asked for
	mu          sync.Mutex
}

// verify checks the request's one DPoP proof: well formed, signed by the key it
// carries, for this method and URI, fresh and never seen before. origin is the
// scheme and host the client reached this broker by. With an access token the
// proof must also carry its hash. It returns the key's thumbprint; the caller
// compares it with the one the session is bound to.
func (v *proofVerifier) verify(r *http.Request, origin, accessToken string) (jkt string, err error) {
	proofs := r.Header.Values("DPoP")
	switch {
	case len(proofs) == 0:
		return "", &proofError{reason: "the DPoP header is missing"}
	case len(proofs) > 1:
		return "", &proofError{reason: "there is more than one DPoP header"}
	case len(proofs[0]) > maxProofBytes:
		return "", &proofError{reason: "the proof is too long"}
	}
	jkt, claims, err := openProof(proofs[0])
	if err != nil {
		return "", err
	}

	if claims.htm != r.Method {
		return "", &proofError{reason: "htm is not this request's method"}
	}
	if !sameURI(claims.htu, origin, r.URL.EscapedPath()) {
		return "", &proofError{reason: "htu is not this request's URI"}
	}
	if accessToken != "" && claims.ath != tokenHash(accessToken) {
		return "", &proofError{reason: "ath is not the access token's hash"}
	}
	now := v.now()
	// Compared as seconds: a wild iat can't overflow a time.Time.
	if age := float64(now.UnixMicro())/1e6 - claims.iat; age > proofWindow.Seconds() || age < -proofWindow.Seconds() {
		return "", &proofError{reason: "iat is too far from the broker's clock"}
	}
	// Before the jti is spent, since the client repeats the request with a new
	// proof anyway.
	if !v.nonceOK(claims.nonce, now) {
		return "", &proofError{reason: "the proof needs the server's nonce", useNonce: true}
	}
	if !v.firstUse(jkt, claims.jti, now) {
		return "", &proofError{reason: "jti was already used"}
	}
	return jkt, nil
}

// proofClaims are the members of a proof's payload that the broker reads.
type proofClaims struct {
	jti, htm, htu, ath, nonce string
	iat                       float64
}

// openProof parses a proof and checks its signature against the key in its own
// header, returning that key's RFC 7638 thumbprint. golang-jwt verifies the
// signature. What it doesn't check is checked here first: a repeated member,
// which it would take the last of, a crit header and the jwk.
func openProof(proof string) (jkt string, claims proofClaims, err error) {
	notJWT := &proofError{reason: "the proof is not a signed JWT"}
	// iat is the only number read, from the payload decoded here: the library's
	// copy of the claims keeps numbers as text, so none overflows there.
	parser := jwt.NewParser(jwt.WithValidMethods([]string{proofAlg}), jwt.WithStrictDecoding(),
		jwt.WithoutClaimsValidation(), jwt.WithJSONNumber())
	parts := strings.Split(proof, ".")
	if len(parts) != 3 {
		return "", claims, notJWT
	}
	header, headerOK := decodePart(parts[0])
	payload, payloadOK := decodePart(parts[1])
	// The signature's encoding too, so a proof that is no JWT is told so first.
	if _, sigErr := parser.DecodeSegment(parts[2]); !headerOK || !payloadOK || sigErr != nil {
		return "", claims, notJWT
	}

	if typ, ok := decodeAs[string](header["typ"]); !ok || typ != "dpop+jwt" {
		return "", claims, &proofError{reason: "typ is not dpop+jwt"}
	}
	if alg, ok := decodeAs[string](header["alg"]); !ok || alg != proofAlg {
		return "", claims, &proofError{reason: "alg is not ES256"}
	}
	if _, ok := header["crit"]; ok { // RFC 7515 §4.1.11: none is understood here
		return "", claims, &proofError{reason: "the proof has a crit header"}
	}
	key, jkt, err := proofKey(header["jwk"])
	if err != nil {
		return "", claims, err
	}
	switch _, err := parser.Parse(proof, func(*jwt.Token) (any, error) { return key, nil }); {
	case errors.Is(err, jwt.ErrTokenMalformed):
		return "", claims, notJWT
	case err != nil:
		return "", claims, &proofError{reason: "the signature does not match the proof's key"}
	}

	var ok [4]bool
	claims.jti, ok[0] = decodeAs[string](payload["jti"])
	claims.htm, ok[1] = decodeAs[string](payload["htm"])
	claims.htu, ok[2] = decodeAs[string](payload["htu"])
	claims.iat, ok[3] = decodeAs[float64](payload["iat"])
	if ok != [4]bool{true, true, true, true} || claims.jti == "" || len(claims.jti) > maxJTIBytes {
		return "", claims, &proofError{reason: "the proof needs jti, htm, htu and iat"}
	}
	claims.ath, _ = decodeAs[string](payload["ath"])     // missing or not a string never matches
	claims.nonce, _ = decodeAs[string](payload["nonce"]) // likewise
	return jkt, claims, nil
}

func decodePart(part string) (object, bool) {
	raw, err := strictBase64.DecodeString(part)
	if err != nil {
		return nil, false
	}
	members, err := decodeObject(raw)
	return members, err == nil
}

// proofKey reads the header's jwk: a public P-256 key and nothing private.
func proofKey(raw jsontext.Value) (key *ecdsa.PublicKey, jkt string, err error) {
	bad := &proofError{reason: "jwk is not a P-256 public key"}
	jwk, err := decodeObject(raw)
	if err != nil {
		return nil, "", bad
	}
	if _, private := jwk["d"]; private {
		return nil, "", &proofError{reason: "jwk has a private key"}
	}
	kty, _ := decodeAs[string](jwk["kty"])
	crv, _ := decodeAs[string](jwk["crv"])
	xText, _ := decodeAs[string](jwk["x"])
	yText, _ := decodeAs[string](jwk["y"])
	x, xErr := strictBase64.DecodeString(xText)
	y, yErr := strictBase64.DecodeString(yText)
	if kty != "EC" || crv != "P-256" || xErr != nil || yErr != nil || len(x) != 32 || len(y) != 32 {
		return nil, "", bad
	}
	point := append(append([]byte{4}, x...), y...) // SEC 1 uncompressed
	key, err = ecdsa.ParseUncompressedPublicKey(elliptic.P256(), point)
	if err != nil { // not on the curve
		return nil, "", bad
	}
	// RFC 7638: the required members in order, with no spaces. x and y are strict
	// base64url, so the text needs no escaping and has one spelling.
	sum := digestOf(`{"crv":"P-256","kty":"EC","x":"` + xText + `","y":"` + yText + `"}`)
	return key, strictBase64.EncodeToString(sum[:]), nil
}

// tokenHash is a proof's ath for an access token (RFC 9449 §4.2).
func tokenHash(token string) string {
	sum := digestOf(token)
	return strictBase64.EncodeToString(sum[:])
}

// sameURI reports whether htu names origin and path. RFC 9449 §4.3 leaves out the
// query and fragment; scheme and host compare in any case, and a default port is
// the same as none.
func sameURI(htu, origin, path string) bool {
	u, err := url.Parse(htu)
	if err != nil || u.User != nil || u.Opaque != "" {
		return false
	}
	htuPath := u.EscapedPath()
	if htuPath == "" {
		htuPath = "/"
	}
	return canonicalOrigin(u.Scheme, u.Host) == origin && htuPath == path
}

// canonicalOrigin is scheme://host in lower case, without a default port.
func canonicalOrigin(scheme, host string) string {
	scheme, host = strings.ToLower(scheme), strings.ToLower(host)
	switch scheme {
	case "http":
		host = strings.TrimSuffix(host, ":80")
	case "https":
		host = strings.TrimSuffix(host, ":443")
	}
	return scheme + "://" + host
}

// firstUse records a proof's jti and reports whether it is new for this key. Ids
// are kept past the point where the proof's iat would refuse it anyway.
func (v *proofVerifier) firstUse(jkt, jti string, now time.Time) bool {
	id := digestOf(jkt + "\x00" + jti)
	v.mu.Lock()
	defer v.mu.Unlock()
	if !now.Before(v.pruneAt) {
		for old, until := range v.seen {
			if now.After(until) {
				delete(v.seen, old)
			}
		}
		v.pruneAt = now.Add(proofWindow)
	}
	if _, used := v.seen[id]; used {
		return false
	}
	// An iat a window ahead stays good for two.
	v.seen[id] = now.Add(2 * proofWindow)
	return true
}

// nonce returns the current server nonce, or "" when none is asked for. It is a
// keyed hash of the time, so there is nothing to store.
func (v *proofVerifier) nonce(now time.Time) string {
	if len(v.nonceSecret) == 0 {
		return ""
	}
	mac := hmac.New(sha256.New, v.nonceSecret)
	var period [8]byte
	//nolint:gosec // G115: a bit pattern to hash, not a number to compare
	binary.BigEndian.PutUint64(period[:], uint64(now.Unix()/int64(nonceLife.Seconds())))
	mac.Write(period[:])
	return strictBase64.EncodeToString(mac.Sum(nil)[:16])
}

func (v *proofVerifier) nonceOK(nonce string, now time.Time) bool {
	if len(v.nonceSecret) == 0 {
		return true
	}
	current := hmac.Equal([]byte(nonce), []byte(v.nonce(now)))
	previous := hmac.Equal([]byte(nonce), []byte(v.nonce(now.Add(-nonceLife))))
	return current || previous
}
