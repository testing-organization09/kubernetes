/*
Copyright 2024 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package httputil

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/munnerz/goautoneg"
)

const (
	MediaTypeTextPlain       = "text/plain"
	MediaTypeApplicationJSON = "application/json"
)

// ErrUnsupportedMediaType is the error returned when the request's
// Accept header does not contain "text/plain".
var ErrUnsupportedMediaType = fmt.Errorf("media type not acceptable, must be: text/plain")

// ErrNotAcceptable is the error returned when the request's
// Accept header does not contain a supported media type.
var ErrNotAcceptable = fmt.Errorf("not acceptable")

// AcceptableMediaType checks if the request's Accept header contains
// a supported media type with optional "charset=utf-8" parameter.
func AcceptableMediaType(r *http.Request) bool {
	accepts := goautoneg.ParseAccept(r.Header.Get("Accept"))
	for _, accept := range accepts {
		if !mediaTypeMatches(accept) {
			continue
		}
		if len(accept.Params) == 0 {
			return true
		}
		if len(accept.Params) == 1 {
			if charset, ok := accept.Params["charset"]; ok && strings.EqualFold(charset, "utf-8") {
				return true
			}
		}
	}
	return false
}

// NegotiateMediaTypeWithVersion negotiates the media type from the request Accept header,
// also validating the "v" (version), "g" (group), and "as" (kind) parameters for JSON types.
func NegotiateMediaTypeWithVersion(r *http.Request, supportedMediaTypes []string, version, group, kind string) (string, error) {
	acceptHeader := r.Header.Get("Accept")

	// If the accept header is empty, default to text/plain if supported.
	if acceptHeader == "" {
		if contains(supportedMediaTypes, MediaTypeTextPlain) {
			return MediaTypeTextPlain, nil
		}
	}

	clauses := goautoneg.ParseAccept(acceptHeader)
	for _, clause := range clauses {
		for _, smt := range supportedMediaTypes {
			slashIndex := strings.Index(smt, "/")
			if slashIndex == -1 {
				// Invalid media type
				continue
			}
			supportedType := smt[0:slashIndex]
			supportedSubType := smt[slashIndex+1:]

			match := false
			switch {
			// Exact match: "application/json" == "application/json"
			case clause.Type == supportedType && clause.SubType == supportedSubType:
				match = true
			// Wildcard subtype: "application/*" matches "application/json"
			case clause.Type == supportedType && clause.SubType == "*":
				match = true
			// Wildcard type: "*/*" matches any
			case clause.Type == "*" && clause.SubType == "*":
				match = true
			}

			if match {
				if isAcceptableMediaType(smt, &clause, version, group, kind) {
					return smt, nil
				}
			}
		}
	}

	return "", supportedMediaTypesError(supportedMediaTypes, version, group, kind)
}

func isAcceptableMediaType(supportedMediaType string, clause *goautoneg.Accept, version, group, kind string) bool {
	if supportedMediaType != MediaTypeApplicationJSON {
		return true
	}
	// For JSON, we must validate the g,v,as parameters.
	return isAcceptableJSON(clause.Params, version, group, kind)
}

func isAcceptableJSON(params map[string]string, version, group, kind string) bool {
	if v, ok := params["v"]; !ok || v != version {
		return false
	}
	if g, ok := params["g"]; !ok || g != group {
		return false
	}
	if as, ok := params["as"]; !ok || as != kind {
		return false
	}
	return true
}

func supportedMediaTypesError(supportedMediaTypes []string, version, group, kind string) error {
	var supportedAccepts strings.Builder
	for i, smt := range supportedMediaTypes {
		if i > 0 {
			supportedAccepts.WriteString(", ")
		}

		supportedAccepts.WriteString(smt)
		if smt == MediaTypeApplicationJSON {
			params := fmt.Sprintf(";v=%s;g=%s;as=%s", version, group, kind)
			supportedAccepts.WriteString(params)
		}
	}
	return fmt.Errorf("%w: supported media types are: %s", ErrNotAcceptable, supportedAccepts.String())
}

func mediaTypeMatches(a goautoneg.Accept) bool {
	return (a.Type == "text" || a.Type == "*") &&
		(a.SubType == "plain" || a.SubType == "*")
}

func contains(slice []string, item string) bool {
	for _, s := range slice {
		if s == item {
			return true
		}
	}
	return false
}
