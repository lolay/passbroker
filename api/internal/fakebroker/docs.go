// Copyright 2026 Lolay, Inc.
// SPDX-License-Identifier: Apache-2.0

package fakebroker

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"slices"
	"strings"

	"github.com/goccy/go-yaml"

	passbroker "github.com/lolay/passbroker/api/contract"
	"github.com/lolay/passbroker/internal/broker/gen"
)

//go:embed docs.html
var docsPage string

// docs is the contract as the broker serves it, made once.
type docs struct {
	openAPI []byte // the document as JSON
	page    []byte
}

// document is what the page shows of the OpenAPI document.
type document struct {
	Paths      map[string]pathItem `json:"paths"`
	Components struct {
		Schemas   map[string]json.RawMessage `json:"schemas"`
		Responses map[string]response        `json:"responses"`
	} `json:"components"`
	Info struct {
		Title       string `json:"title"`
		Version     string `json:"version"`
		Description string `json:"description"`
	} `json:"info"`
}

// pathItem has the methods the contract uses, in the order the page shows them.
type pathItem struct {
	Get  *operation `json:"get"`
	Post *operation `json:"post"`
}

type operation struct {
	Responses   map[string]response `json:"responses"`
	OperationID string              `json:"operationId"`
	Summary     string              `json:"summary"`
	Description string              `json:"description"`
}

// row is one operation on the page.
type row struct {
	Op           *operation
	Method, Path string
}

type response struct {
	Ref         string `json:"$ref"`
	Description string `json:"description"`
}

// loadDocs turns the embedded OpenAPI document into JSON and into a page.
func loadDocs() (docs, error) {
	var tree any
	if err := yaml.Unmarshal(passbroker.OpenAPIYAML, &tree); err != nil {
		return docs{}, fmt.Errorf("read the OpenAPI document: %w", err)
	}
	raw, err := json.Marshal(tree)
	if err != nil {
		return docs{}, fmt.Errorf("write the OpenAPI document as JSON: %w", err)
	}
	var doc document
	if err = json.Unmarshal(raw, &doc); err != nil {
		return docs{}, fmt.Errorf("read the OpenAPI document's parts: %w", err)
	}

	page, err := template.New("docs").Funcs(template.FuncMap{
		"row": func(method, path string, op *operation) row { return row{Op: op, Method: method, Path: path} },
		"indent": func(raw json.RawMessage) (string, error) {
			var b bytes.Buffer
			failed := json.Indent(&b, raw, "", "  ")
			return b.String(), failed
		},
		"refName": func(ref string) string { return ref[strings.LastIndexByte(ref, '/')+1:] },
	}).Parse(docsPage)
	if err != nil {
		return docs{}, fmt.Errorf("parse the docs page: %w", err)
	}
	var html bytes.Buffer
	if err := page.Execute(&html, doc); err != nil {
		return docs{}, fmt.Errorf("render the docs page: %w", err)
	}
	return docs{openAPI: raw, page: html.Bytes()}, nil
}

// getIndex sends a browser to the page and gives anything else the index.
func (b *Broker) getIndex(w http.ResponseWriter, r *http.Request) error {
	w.Header().Set("Vary", "Accept")
	if slices.ContainsFunc(r.Header.Values("Accept"), func(accept string) bool {
		return strings.Contains(strings.ToLower(accept), "text/html")
	}) {
		w.Header().Set("Location", "/session/v1/docs")
		w.WriteHeader(http.StatusSeeOther)
		return nil
	}
	origin := originOf(r)
	return b.writeData(w, r, http.StatusOK, gen.IndexEnvelope{Data: gen.ContractIndex{
		Openapi:       origin + "/session/v1/openapi.json",
		Docs:          origin + "/session/v1/docs",
		OauthMetadata: origin + "/.well-known/oauth-authorization-server",
	}})
}

func (b *Broker) getOpenAPIDocument(w http.ResponseWriter, r *http.Request) error {
	w.Header().Set("Content-Type", "application/json")
	b.writeBody(w, r, b.docs.openAPI)
	return nil
}

func (b *Broker) getDocs(w http.ResponseWriter, r *http.Request) error {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'")
	b.writeBody(w, r, b.docs.page)
	return nil
}
