// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package fakebroker

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"io"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/go-playground/validator/v10"

	"github.com/lolay/passbroker/internal/broker/gen"
)

const maxBodyBytes = 64 << 10

var (
	errNotObject = errors.New("not a JSON object")
	errRepeated  = errors.New("a member is repeated")
)

// object is a JSON object's members as sent, each still encoded.
type object = map[string]jsontext.Value

// decodeObject splits a JSON object into its members. json/v2 tells names apart
// by case, keeps unknown ones and refuses a repeated one at any depth, so what
// is checked is what was sent.
func decodeObject(raw []byte) (object, error) {
	var members object
	err := json.Unmarshal(raw, &members)
	switch {
	case errors.Is(err, jsontext.ErrDuplicateName):
		return nil, errRepeated
	case err != nil || members == nil: // null leaves the map nil
		return nil, errNotObject
	}
	return members, nil
}

// decodeAs reads one JSON value as a T. A missing value, null and a value of
// another type are all false.
func decodeAs[T any](raw jsontext.Value) (T, bool) {
	var v T
	if len(raw) == 0 || string(raw) == "null" || json.Unmarshal(raw, &v) != nil {
		var zero T
		return zero, false
	}
	return v, true
}

// cappedBody reads r's body up to maxBodyBytes. Past it, MaxBytesReader has the
// server close the connection, which only the server's own writer can be told,
// so the wrappers are taken off first.
func cappedBody(w http.ResponseWriter, r *http.Request) io.ReadCloser {
	for {
		wrapper, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return http.MaxBytesReader(w, r.Body, maxBodyBytes)
		}
		w = wrapper.Unwrap()
	}
}

// --- JSON bodies --------------------------------------------------------------

// readJSON returns the members of a request's JSON object.
func readJSON(w http.ResponseWriter, r *http.Request) (object, error) {
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != "application/json" {
		return nil, blankProblem(http.StatusUnsupportedMediaType, "the body must be application/json")
	}
	body, err := io.ReadAll(cappedBody(w, r))
	if err != nil {
		if _, tooLong := errors.AsType[*http.MaxBytesError](err); tooLong {
			return nil, blankProblem(http.StatusRequestEntityTooLarge, "the body is too long")
		}
		return nil, blankProblem(http.StatusBadRequest, "the body could not be read")
	}
	// Syntax and UTF-8 first: a body that isn't JSON is 400 whatever it starts as.
	if !jsontext.Value(body).IsValid(jsontext.AllowDuplicateNames(true)) {
		return nil, blankProblem(http.StatusBadRequest, "the body is not valid JSON")
	}
	members, err := decodeObject(body)
	switch {
	case errors.Is(err, errNotObject):
		return nil, validationProblem(fieldError("#", "must be an object"))
	case err != nil:
		return nil, blankProblem(http.StatusBadRequest, "the body repeats a member")
	}
	return members, nil
}

// newBodyValidator checks the structs decodeMembers fills. It names a field as
// its JSON tag does, and `enum` asks an enum type whether it knows the value.
func newBodyValidator() (*validator.Validate, error) {
	v := validator.New(validator.WithRequiredStructEnabled())
	v.RegisterTagNameFunc(func(f reflect.StructField) string { return f.Tag.Get("json") })
	err := v.RegisterValidation("enum", func(fl validator.FieldLevel) bool {
		e, ok := reflect.TypeAssert[interface{ Valid() bool }](fl.Field())
		return ok && e.Valid()
	})
	return v, err
}

// decodeMembers fills the struct dst points to from an object's members, matching
// each field's json tag exactly, and validates it. at is the object's pointer.
// Every member the struct has no field for is reported, then every field that was
// sent as another type, null included, or that fails validation, in the struct's
// order and with the field's `detail` tag. json/v2 would stop at the first.
func (b *Broker) decodeMembers(at string, members object, dst any) ([]gen.ProblemError, error) {
	fields := reflect.ValueOf(dst).Elem()
	unknown := maps.Clone(members)
	wrong := map[string]bool{}
	for f, v := range fields.Fields() {
		name := f.Tag.Get("json")
		raw, sent := unknown[name]
		delete(unknown, name)
		if sent && (string(raw) == "null" || json.Unmarshal(raw, v.Addr().Interface()) != nil) {
			wrong[name] = true
			v.SetZero()
		}
	}
	if err := b.bodies.Struct(dst); err != nil {
		failed, ok := errors.AsType[validator.ValidationErrors](err)
		if !ok {
			return nil, err
		}
		for _, f := range failed {
			wrong[f.Field()] = true
		}
	}

	var errs []gen.ProblemError
	for name := range unknown {
		errs = append(errs, fieldError(pointer(at, name), "is not a member this request accepts"))
	}
	slices.SortFunc(errs, func(a, b gen.ProblemError) int { return strings.Compare(*a.Pointer, *b.Pointer) })
	for f := range fields.Type().Fields() {
		if name := f.Tag.Get("json"); wrong[name] {
			detail := f.Tag.Get("detail")
			if detail == "" {
				detail = "has the wrong type"
			}
			errs = append(errs, fieldError(pointer(at, name), detail))
		}
	}
	return errs, nil
}

func fieldError(pointer, detail string) gen.ProblemError {
	return gen.ProblemError{Detail: detail, Pointer: &pointer}
}

// pointer appends a member name to a JSON Pointer in URI fragment form.
func pointer(parent, name string) string {
	return parent + "/" + url.PathEscape(strings.NewReplacer("~", "~0", "/", "~1").Replace(name))
}

// --- Bodies of operations 5 and 11 --------------------------------------------

// createAskBody is gen.CreateAskRequest as it is decoded, its providers one by
// one so that each is reported by its own pointer.
type createAskBody struct {
	Kind      gen.CreateAskRequestKind `json:"kind" validate:"enum" detail:"must be ADD or EXTEND"`
	Providers []jsontext.Value         `json:"providers" validate:"required" detail:"must be a list"`
}

// newAskProviderBody is gen.NewAskProvider. Provider is a pointer so that "" is
// told from a member that wasn't sent: it is an unknown provider, not a bad body.
type newAskProviderBody struct {
	Provider     *string `json:"provider" validate:"required" detail:"must be a string"`
	GrantSeconds int     `json:"grantSeconds" validate:"min=1" detail:"must be a whole number of seconds, at least 1"`
}

// confirmClearedBody is gen.ConfirmClearedRequest.
type confirmClearedBody struct {
	Providers []jsontext.Value `json:"providers" validate:"required" detail:"must be a list"`
}

func (b *Broker) readCreateAsk(w http.ResponseWriter, r *http.Request) (gen.CreateAskRequest, error) {
	var req gen.CreateAskRequest
	members, err := readJSON(w, r)
	if err != nil {
		return req, err
	}
	var body createAskBody
	errs, err := b.decodeMembers("#", members, &body)
	if err != nil {
		return req, err
	}
	req.Kind = body.Kind
	if req.Kind == gen.CreateAskRequestKindADD && body.Providers != nil && len(body.Providers) == 0 {
		errs = append(errs, fieldError("#/providers", "must name at least one provider"))
	}
	req.Providers = make([]gen.NewAskProvider, 0, len(body.Providers))
	for i, item := range body.Providers {
		at := "#/providers/" + strconv.Itoa(i)
		fields, err := decodeObject(item)
		if err != nil {
			errs = append(errs, fieldError(at, "must be an object"))
			continue
		}
		var p newAskProviderBody
		found, err := b.decodeMembers(at, fields, &p)
		if err != nil {
			return req, err
		}
		errs = append(errs, found...)
		next := gen.NewAskProvider{GrantSeconds: p.GrantSeconds}
		if p.Provider != nil {
			next.Provider = *p.Provider
			if slices.ContainsFunc(req.Providers, func(q gen.NewAskProvider) bool { return q.Provider == next.Provider }) {
				errs = append(errs, fieldError(at+"/provider", "is already in the list"))
			}
		}
		req.Providers = append(req.Providers, next)
	}
	if len(errs) > 0 {
		return req, validationProblem(errs...)
	}
	return req, nil
}

func (b *Broker) readConfirmCleared(w http.ResponseWriter, r *http.Request) (gen.ConfirmClearedRequest, error) {
	var req gen.ConfirmClearedRequest
	members, err := readJSON(w, r)
	if err != nil {
		return req, err
	}
	var body confirmClearedBody
	errs, err := b.decodeMembers("#", members, &body)
	if err != nil {
		return req, err
	}
	for i, item := range body.Providers {
		id, ok := decodeAs[string](item)
		if !ok {
			errs = append(errs, fieldError("#/providers/"+strconv.Itoa(i), "must be a string"))
		}
		req.Providers = append(req.Providers, id)
	}
	if len(errs) > 0 {
		return req, validationProblem(errs...)
	}
	return req, nil
}

// --- Forms of the OAuth endpoints ---------------------------------------------

// form is a request's body parameters, each sent once and not empty.
type form map[string]string

// readForm reads an OAuth request. Unknown parameters are kept and never looked
// at, an empty one counts as not sent, and a repeated one is refused (RFC 6749
// §3.2). The query string is not read.
func readForm(w http.ResponseWriter, r *http.Request) (form, error) {
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != "application/x-www-form-urlencoded" {
		return nil, invalidRequest("the body must be application/x-www-form-urlencoded")
	}
	body, err := io.ReadAll(cappedBody(w, r))
	if err != nil {
		return nil, invalidRequest("the body could not be read, or is too long")
	}
	values, err := url.ParseQuery(string(body))
	if err != nil {
		return nil, invalidRequest("the body is not a valid form")
	}
	f := form{}
	for name, vs := range values {
		if len(vs) > 1 {
			return nil, invalidRequest("a parameter is repeated")
		}
		if vs[0] != "" {
			f[name] = vs[0]
		}
	}
	return f, nil
}

// clientID checks client_id, which only refresh and revoke may leave out.
func (f form) clientID(required bool) error {
	switch id := f["client_id"]; {
	case id == "" && required:
		return invalidRequest("client_id is missing")
	case id != "" && !gen.DeviceAuthorizationRequestClientID(id).Valid():
		return oauthProblem(gen.OAuthErrorErrorInvalidClient, "client_id is not one this broker knows")
	}
	return nil
}

// readSource reads the source parameter. It needs every member; one it doesn't
// know is ignored, as OAuth parameters are, so a newer CLI can add one.
func readSource(raw string) (gen.Source, error) {
	var src gen.Source
	members, err := decodeObject([]byte(raw))
	if err != nil {
		return src, invalidRequest("source must be a JSON object")
	}
	for _, m := range []struct {
		to   *string
		name string
	}{
		{&src.Repository, "repository"},
		{&src.Ref, "ref"},
		{&src.Commit, "commit"},
		{&src.Host, "host"},
		{&src.Os, "os"},
		{&src.Arch, "arch"},
		{&src.CliVersion, "cliVersion"},
	} {
		value, ok := decodeAs[string](members[m.name])
		if !ok {
			return src, invalidRequest("source." + m.name + " must be a string")
		}
		*m.to = value
	}
	platform, ok := decodeAs[gen.Platform](members["platform"])
	if !ok || !platform.Valid() {
		return src, invalidRequest("source.platform is not one this broker knows")
	}
	src.Platform = platform
	return src, nil
}

func (b *Broker) readLocalDeclines(raw string) ([]gen.LocalDecline, error) {
	if raw == "" {
		return nil, nil
	}
	bad := invalidRequest("local_declines must be a JSON list of a known provider and reason")
	items, ok := decodeAs[[]jsontext.Value](jsontext.Value(raw))
	if !ok {
		return nil, bad
	}
	declines := make([]gen.LocalDecline, 0, len(items))
	for _, item := range items {
		fields, err := decodeObject(item)
		if err != nil {
			return nil, bad
		}
		id, _ := decodeAs[string](fields["provider"])
		reason, _ := decodeAs[gen.LocalDeclineReason](fields["reason"])
		if b.provider(id) == nil || !reason.Valid() {
			return nil, bad
		}
		declines = append(declines, gen.LocalDecline{Provider: id, Reason: reason})
	}
	return declines, nil
}
