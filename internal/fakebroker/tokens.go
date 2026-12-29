// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package fakebroker

import (
	"context"
	"fmt"
	"time"

	"github.com/lolay/passbroker/internal/broker/gen"
)

// TokenSource mints the provider tokens operation 8 hands out. It is called with
// no lock held, so it may take its time. An error is logged, unless it is a
// *ProviderError, so it must hold no token.
type TokenSource interface {
	Mint(ctx context.Context, req MintRequest) (gen.MintedToken, error)
}

// MintRequest is one mint inside a live grant.
type MintRequest struct {
	Now        time.Time
	Provider   string
	Identity   string // the provider account the grant acts as
	Session    string // the session's name
	Connection gen.ConnectionKind
	Count      int // how many mints this broker has made, this one included
}

// ProviderError is a provider refusing a token for a grant that still stands. Its
// text reaches the client as the provider's own error.
type ProviderError struct{ Detail string }

func (e *ProviderError) Error() string { return e.Detail }

// fakeTokens mints useless values in each provider's shape, easy to spot in a log.
type fakeTokens struct{ ttl time.Duration }

// Mint returns a value that names the session and the mint.
func (f fakeTokens) Mint(_ context.Context, req MintRequest) (gen.MintedToken, error) {
	var t gen.MintedToken
	expires := req.Now.Add(f.ttl)
	renew := req.Now.Add(f.ttl * 4 / 5).Truncate(time.Microsecond)
	text := fmt.Sprintf("FAKE-%s-%d", req.Session, req.Count)
	if req.Connection == gen.ConnectionKindAPITOKEN {
		err := t.FromAPIToken(gen.APIToken{Kind: gen.APITokenKindAPITOKEN, Provider: req.Provider, Token: text})
		return t, err
	}
	switch req.Provider {
	case "aws":
		err := t.FromAWSCredentials(gen.AWSCredentials{
			Kind: gen.AWSCredentialsKindAWSCREDENTIALS, Provider: req.Provider,
			AccessKeyID:     fmt.Sprintf("ASIAFAKE%012d", req.Count),
			SecretAccessKey: text, SessionToken: text,
			ExpiresAt: expires, RenewAfter: renew,
		})
		return t, err
	case "gcp":
		text = "ya29." + text
	case "github":
		text = "gho_" + text
	}
	err := t.FromOAuth2AccessToken(gen.OAuth2AccessToken{
		Kind: gen.OAuth2AccessTokenKindOAUTH2ACCESSTOKEN, Provider: req.Provider,
		AccessToken: text, ExpiresAt: expires, RenewAfter: renew,
	})
	return t, err
}
