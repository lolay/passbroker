package fakebroker

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/lolay/passbroker/internal/broker/gen"
)

const maxBodyBytes = 64 << 10

var errNotObject = errors.New("not a JSON object")

// decodeObject splits a JSON object into its members. Unlike decoding into a
// struct, it tells names apart by case and refuses a repeated one, so what is
// checked is what was sent.
func decodeObject(raw []byte) (map[string]json.RawMessage, error) {
	if !utf8.Valid(raw) || !json.Valid(raw) {
		return nil, errNotObject
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, errNotObject
	}
	members := map[string]json.RawMessage{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, errNotObject
		}
		name, _ := tok.(string)
		if _, repeated := members[name]; repeated {
			return nil, fmt.Errorf("member %q is repeated", name)
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, errNotObject
		}
		members[name] = value
	}
	return members, nil
}

// decodeAs reads one JSON value as a T. A missing value, null and a value of
// another type are all false.
func decodeAs[T any](raw json.RawMessage) (T, bool) {
	var v T
	if len(raw) == 0 || string(raw) == "null" || json.Unmarshal(raw, &v) != nil {
		var zero T
		return zero, false
	}
	return v, true
}

// --- JSON bodies of /session/v1 routes ----------------------------------------

// readJSON returns the members of a request's JSON object.
func readJSON(w http.ResponseWriter, r *http.Request) (map[string]json.RawMessage, error) {
	if mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mediaType != "application/json" {
		return nil, blankProblem(http.StatusUnsupportedMediaType, "the body must be application/json")
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		if _, tooLong := errors.AsType[*http.MaxBytesError](err); tooLong {
			return nil, blankProblem(http.StatusRequestEntityTooLarge, "the body is too long")
		}
		return nil, blankProblem(http.StatusBadRequest, "the body could not be read")
	}
	if !utf8.Valid(body) || !json.Valid(body) {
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

func fieldError(pointer, detail string) gen.ProblemError {
	return gen.ProblemError{Detail: detail, Pointer: &pointer}
}

// pointer appends a member name to a JSON Pointer in URI fragment form.
func pointer(parent, name string) string {
	return parent + "/" + url.PathEscape(strings.NewReplacer("~", "~0", "/", "~1").Replace(name))
}

// unknownMembers reports each member that isn't one of names, in a stable order.
func unknownMembers(parent string, members map[string]json.RawMessage, names ...string) []gen.ProblemError {
	var errs []gen.ProblemError
	for name := range members {
		if !slices.Contains(names, name) {
			errs = append(errs, fieldError(pointer(parent, name), "is not a member this request accepts"))
		}
	}
	slices.SortFunc(errs, func(a, b gen.ProblemError) int { return strings.Compare(*a.Pointer, *b.Pointer) })
	return errs
}

func readCreateAsk(w http.ResponseWriter, r *http.Request) (gen.CreateAskRequest, error) {
	var req gen.CreateAskRequest
	members, err := readJSON(w, r)
	if err != nil {
		return req, err
	}
	errs := unknownMembers("#", members, "kind", "providers")
	var ok bool
	if req.Kind, ok = decodeAs[gen.CreateAskRequestKind](members["kind"]); !ok || !req.Kind.Valid() {
		errs = append(errs, fieldError("#/kind", "must be ADD or EXTEND"))
	}
	items, ok := decodeAs[[]json.RawMessage](members["providers"])
	switch {
	case !ok:
		errs = append(errs, fieldError("#/providers", "must be a list"))
	case req.Kind == gen.CreateAskRequestKindADD && len(items) == 0:
		errs = append(errs, fieldError("#/providers", "must name at least one provider"))
	}
	req.Providers = make([]gen.NewAskProvider, 0, len(items))
	for i, item := range items {
		at := "#/providers/" + strconv.Itoa(i)
		fields, err := decodeObject(item)
		if err != nil {
			errs = append(errs, fieldError(at, "must be an object with no repeated member"))
			continue
		}
		errs = append(errs, unknownMembers(at, fields, "provider", "grantSeconds")...)
		var p gen.NewAskProvider
		if p.Provider, ok = decodeAs[string](fields["provider"]); !ok {
			errs = append(errs, fieldError(at+"/provider", "must be a string"))
		} else if slices.ContainsFunc(req.Providers, func(q gen.NewAskProvider) bool { return q.Provider == p.Provider }) {
			errs = append(errs, fieldError(at+"/provider", "is already in the list"))
		}
		if p.GrantSeconds, ok = decodeAs[int](fields["grantSeconds"]); !ok || p.GrantSeconds < 1 {
			errs = append(errs, fieldError(at+"/grantSeconds", "must be a whole number of seconds, at least 1"))
		}
		req.Providers = append(req.Providers, p)
	}
	if len(errs) > 0 {
		return req, validationProblem(errs...)
	}
	return req, nil
}

func readConfirmCleared(w http.ResponseWriter, r *http.Request) (gen.ConfirmClearedRequest, error) {
	var req gen.ConfirmClearedRequest
	members, err := readJSON(w, r)
	if err != nil {
		return req, err
	}
	errs := unknownMembers("#", members, "providers")
	items, ok := decodeAs[[]json.RawMessage](members["providers"])
	if !ok {
		errs = append(errs, fieldError("#/providers", "must be a list"))
	}
	for i, item := range items {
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
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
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
	items, ok := decodeAs[[]json.RawMessage](json.RawMessage(raw))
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
