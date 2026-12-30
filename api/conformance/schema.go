// Copyright 2026 Lolay, Inc.
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"encoding/json"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/stretchr/testify/require"

	passbroker "github.com/lolay/passbroker/api/contract"
)

// contract is the OpenAPI document, to check what a broker answers.
type contract struct {
	events     *openapi3.Schema // of one event's data
	basePath   string
	operations []operation
}

type operation struct {
	op     *openapi3.Operation
	path   *regexp.Regexp
	method string
}

var parameter = regexp.MustCompile(`\\\{[^}]*\\\}`)

func loadContract(t *testing.T, baseURL string) *contract {
	t.Helper()
	doc, err := openapi3.NewLoader().LoadFromData(passbroker.OpenAPIYAML)
	require.NoError(t, err, "read the OpenAPI document")
	base, err := url.Parse(baseURL)
	require.NoError(t, err, "Target.BaseURL")
	c := &contract{basePath: base.EscapedPath()}
	for path, item := range doc.Paths.Map() {
		pattern := regexp.MustCompile("^" + parameter.ReplaceAllString(regexp.QuoteMeta(path), `[^/:]+`) + "$")
		for method, op := range item.Operations() {
			c.operations = append(c.operations, operation{op: op, path: pattern, method: method})
		}
	}
	c.events = doc.Components.Schemas["SessionEvent"].Value
	return c
}

// matches checks a JSON value against a schema of the document.
func matches(t *testing.T, schema *openapi3.Schema, raw []byte, what string) {
	t.Helper()
	var v any
	require.NoError(t, json.Unmarshal(raw, &v), "%s is not JSON: %s", what, raw)
	err := schema.VisitJSON(v, openapi3.EnableJSONSchema2020(), openapi3.VisitAsResponse())
	require.NoError(t, err, "%s does not match the OpenAPI document: %s", what, raw)
}

// check holds a response to what the document says its operation answers. A call
// to no operation, which some cases make on purpose, isn't held to anything.
func (c *contract) check(t *testing.T, req *http.Request, r *reply) {
	t.Helper()
	path := strings.TrimPrefix(req.URL.EscapedPath(), c.basePath)
	i := slices.IndexFunc(c.operations, func(o operation) bool {
		return o.method == req.Method && o.path.MatchString(path)
	})
	if i < 0 {
		return
	}
	what := req.Method + " " + path + " " + strconv.Itoa(r.status)
	response := c.operations[i].op.Responses.Status(r.status)
	if response == nil {
		response = c.operations[i].op.Responses.Default()
	}
	require.NotNil(t, response, "%s is not a status the document has: %s", what, r.body)
	content := response.Value.Content
	if len(content) == 0 {
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.header.Get("Content-Type"))
	require.NoError(t, err, "%s has no Content-Type", what)
	media := content[mediaType]
	require.NotNil(t, media, "%s: the document has no %s there", what, mediaType)
	if media.Schema == nil || (mediaType != "application/json" && mediaType != "application/problem+json") {
		return
	}
	matches(t, media.Schema.Value, r.body, what)
}
