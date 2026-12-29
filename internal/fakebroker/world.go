// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package fakebroker

import (
	"fmt"
	"slices"
	"strings"

	"github.com/lolay/passbroker/internal/broker/gen"
)

// longestGrantSeconds is 36 hours, which nothing raises (specs/session-v1.md
// "Grant length").
const longestGrantSeconds = 129600

// Provider is one row of the catalog, with how the fake person is connected to it.
type Provider struct {
	Connection gen.ConnectionKind
	gen.Provider
}

// Organization is one the fake people belong to.
type Organization struct {
	Slug string
	Name string
	// DefaultProviders are asked for when a start names none.
	DefaultProviders []string
	// MaxGrantSeconds plays an organization's own policy. Zero means the broker's.
	MaxGrantSeconds int
}

// Person is someone who can answer an ask.
type Person struct {
	AccountID   string
	Email       string
	Username    string
	DisplayName string
	// Organizations has the slugs of those the person belongs to; a start that
	// names none goes to the first.
	Organizations []string
}

// DefaultConfig is operation 12's answer with today's values.
func DefaultConfig() gen.Config {
	return gen.Config{
		AskSeconds:          300,
		SignupAskSeconds:    900,
		PollIntervalSeconds: 5,
		DefaultGrantSeconds: 1800,
		MaxGrantSeconds:     longestGrantSeconds,
		AccessTokenSeconds:  600,
		HeartbeatSeconds:    15,
		StaleSeconds:        45,
		FallbackPollSeconds: 15,
		FailClosedSeconds:   120,
		MaxWaitSeconds:      30,
	}
}

// DefaultProviders is the fake's catalog. aws has a lower maximum, so a grant can
// be too long for one provider alone.
func DefaultProviders() []Provider {
	row := func(id, name, docs string, maxGrant int, deliveries ...gen.Delivery) Provider {
		return Provider{Connection: gen.ConnectionKindOAUTH,
			ID: id, DisplayName: name, DocsURL: docs, MaxGrantSeconds: maxGrant, Deliveries: deliveries}
	}
	return []Provider{
		row("gcp", "Google Cloud", "https://docs.cloud.google.com/sdk/gcloud", longestGrantSeconds,
			gen.DeliveryTOKENFILE, gen.DeliveryMETADATAEMULATOR),
		row("github", "GitHub", "https://docs.github.com", longestGrantSeconds, gen.DeliveryGITCREDENTIALHELPER),
		row("aws", "AWS", "https://docs.aws.amazon.com", 43200, gen.DeliveryCREDENTIALPROCESS),
		row("azure", "Microsoft Azure", "https://learn.microsoft.com/azure", longestGrantSeconds, gen.DeliveryMETADATAEMULATOR),
		row("databricks", "Databricks", "https://docs.databricks.com", longestGrantSeconds, gen.DeliveryMETADATAEMULATOR),
		row("fake", "Fake", "https://github.com/lolay/passbroker/blob/main/specs/fake-broker.md", longestGrantSeconds,
			gen.DeliveryTOKENFILE),
	}
}

// DefaultOrganizations are the ones DefaultPeople belong to.
func DefaultOrganizations() []Organization {
	return []Organization{
		{Slug: "acme", Name: "Acme", DefaultProviders: []string{"gcp", "github"}},
		{Slug: "globex", Name: "Globex", DefaultProviders: []string{"gcp"}},
	}
}

// DefaultPeople are Alex of acme, who answers when nobody else is named, and Sam
// of globex.
func DefaultPeople() []Person {
	return []Person{
		{
			AccountID: "acct_alex", Email: "alex@example.com", Username: "alex", DisplayName: "Alex Example",
			Organizations: []string{"acme"},
		},
		{
			AccountID: "acct_sam", Email: "sam@example.com", Username: "sam", DisplayName: "Sam Example",
			Organizations: []string{"globex"},
		},
	}
}

// world is what doesn't change once the broker is made: who exists and what they
// can reach.
type world struct {
	providers     []Provider
	organizations []Organization
	people        []Person
	notConnected  []string
	notAllowed    []string
	config        gen.Config
}

// clone copies every slice, so the world shares none with whoever made it.
func (w world) clone() world {
	w.providers = slices.Clone(w.providers)
	for i := range w.providers {
		w.providers[i].Deliveries = slices.Clone(w.providers[i].Deliveries)
	}
	w.organizations = slices.Clone(w.organizations)
	for i := range w.organizations {
		w.organizations[i].DefaultProviders = slices.Clone(w.organizations[i].DefaultProviders)
	}
	w.people = slices.Clone(w.people)
	for i := range w.people {
		w.people[i].Organizations = slices.Clone(w.people[i].Organizations)
	}
	w.notConnected = slices.Clone(w.notConnected)
	w.notAllowed = slices.Clone(w.notAllowed)
	return w
}

func (w *world) validate() error {
	if len(w.people) == 0 {
		return fmt.Errorf("there is nobody to approve")
	}
	for _, p := range w.people {
		if len(p.Organizations) == 0 {
			return fmt.Errorf("%s belongs to no organization", p.Email)
		}
		for _, slug := range p.Organizations {
			if w.organization(slug) == nil {
				return fmt.Errorf("%s belongs to %q, which is not an organization here", p.Email, slug)
			}
		}
	}
	named := slices.Concat(w.notConnected, w.notAllowed)
	for _, o := range w.organizations {
		named = append(named, o.DefaultProviders...)
	}
	for _, id := range named {
		if w.provider(id) == nil {
			return fmt.Errorf("%q is not a provider here", id)
		}
	}
	return nil
}

func (w *world) provider(id string) *Provider {
	if i := slices.IndexFunc(w.providers, func(p Provider) bool { return p.ID == id }); i >= 0 {
		return &w.providers[i]
	}
	return nil
}

func (w *world) organization(slug string) *Organization {
	if i := slices.IndexFunc(w.organizations, func(o Organization) bool { return o.Slug == slug }); i >= 0 {
		return &w.organizations[i]
	}
	return nil
}

// person finds someone by email, username or account id, as a login_hint names
// them.
func (w *world) person(name string) *Person {
	i := slices.IndexFunc(w.people, func(p Person) bool {
		return name != "" && (strings.EqualFold(p.Email, name) || strings.EqualFold(p.Username, name) || p.AccountID == name)
	})
	if i < 0 {
		return nil
	}
	return &w.people[i]
}

// organizationFor is the organization a start by p goes to: the one it named, if
// p belongs to it, or p's first when it named none. Otherwise nil.
func (w *world) organizationFor(p *Person, named string) *Organization {
	if named == "" {
		return w.organization(p.Organizations[0])
	}
	if !slices.Contains(p.Organizations, named) {
		return nil
	}
	return w.organization(named)
}

// maxGrant is the longest grant a session in o can have.
func (w *world) maxGrant(o *Organization) int {
	longest := min(w.config.MaxGrantSeconds, longestGrantSeconds)
	if o != nil && o.MaxGrantSeconds > 0 {
		longest = min(longest, o.MaxGrantSeconds)
	}
	return longest
}
