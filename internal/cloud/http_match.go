/*
Copyright 2026 The gateway-api-openstack Authors.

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

package cloud

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// The selected Amphora mapping targets Octavia 19.0.0's L7 API limits.
// Apply them to the actual predicates, including hostname escaping and the
// extra slash needed to preserve PathPrefix element boundaries.
const (
	gatewayAPIPathLimit         = 1024
	amphoraL7ValueLimit         = 255
	amphoraPolicyPredicateLimit = 50
	posixRepeatLimit            = 255
)

// HTTPPredicateType identifies the request field tested by a physical predicate.
type HTTPPredicateType string

const (
	// HTTPPredicatePath matches the request path.
	HTTPPredicatePath HTTPPredicateType = "PATH"
	// HTTPPredicateHostname matches the request Host header.
	HTTPPredicateHostname HTTPPredicateType = "HOST_NAME"
	// HTTPPredicateHeader matches a named request header.
	HTTPPredicateHeader HTTPPredicateType = "HEADER"
)

// HTTPComparison identifies the comparison used by a physical predicate.
type HTTPComparison string

const (
	// HTTPCompareEqual compares the complete value.
	HTTPCompareEqual HTTPComparison = "EQUAL_TO"
	// HTTPComparePrefix compares the beginning of the value.
	HTTPComparePrefix HTTPComparison = "STARTS_WITH"
	// HTTPCompareRegex matches a regular expression.
	HTTPCompareRegex HTTPComparison = "REGEX"
)

// HTTPMatchVariant is one physical path alternative for a logical match.
// Variant is the existing resource-key slot, independent of the match value.
type HTTPMatchVariant struct {
	Variant   string
	PathType  PathMatchType
	PathValue string
}

// HTTPMatchPredicate is one comparison within a physical match alternative.
// Slot identifies the predicate within its policy's ownership key.
type HTTPMatchPredicate struct {
	Slot       string
	Type       HTTPPredicateType
	Comparison HTTPComparison
	HeaderName string
	Value      string
}

// ExpandHTTPMatch returns the exact physical path alternatives after validating
// every translated predicate. Both admission and the adapter use this mapping.
// It makes no API calls and does not validate the match's action.
func ExpandHTTPMatch(match RouteMatchSpec) ([]HTTPMatchVariant, error) {
	if err := match.Listener.Validate(); err != nil {
		return nil, err
	}
	if match.MatchIndex < 0 || match.HostIndex < 0 || match.Priority < 0 {
		return nil, errors.New("match ordinals and priority must not be negative")
	}
	if match.PathType != PathMatchExact && match.PathType != PathMatchPrefix {
		return nil, fmt.Errorf("unsupported path match type %q", match.PathType)
	}
	path := match.PathValue
	if path == "" {
		path = "/"
	}
	if !strings.HasPrefix(path, "/") {
		return nil, errors.New("match path must start with /")
	}
	// Gateway API accepts ASCII URI characters and percent-encoded octets.
	// Fixed offsets in the rendered PATH expressions therefore count bytes.
	if len(path) > gatewayAPIPathLimit || strings.ContainsFunc(path, func(r rune) bool { return r < '!' || r > '~' }) {
		return nil, fmt.Errorf("match path must contain at most %d printable URI characters", gatewayAPIPathLimit)
	}
	variants := []HTTPMatchVariant{{Variant: "exact", PathType: PathMatchExact, PathValue: path}}
	if match.PathType == PathMatchPrefix {
		path = strings.TrimRight(path, "/")
		if path == "" {
			variants = []HTTPMatchVariant{{Variant: "prefix", PathType: PathMatchPrefix, PathValue: "/"}}
		} else {
			variants[0].PathValue = path
			variants = append(variants, HTTPMatchVariant{Variant: "prefix", PathType: PathMatchPrefix, PathValue: path + "/"})
		}
	}
	for _, variant := range variants {
		predicates := HTTPMatchPredicates(match, variant)
		if len(predicates) > amphoraPolicyPredicateLimit {
			return nil, fmt.Errorf("match requires %d Octavia L7 rules, limit is %d", len(predicates), amphoraPolicyPredicateLimit)
		}
		for _, predicate := range predicates {
			if predicate.Type == HTTPPredicateHeader && predicate.HeaderName == "" {
				return nil, errors.New("header name cannot be matched literally by Octavia")
			}
			if n := utf8.RuneCountInString(predicate.HeaderName); n > amphoraL7ValueLimit {
				return nil, fmt.Errorf("translated L7 header name has %d characters, Octavia limit is %d", n, amphoraL7ValueLimit)
			}
			if n := utf8.RuneCountInString(predicate.Value); n > amphoraL7ValueLimit {
				return nil, fmt.Errorf("translated L7 %s value has %d characters, Octavia limit is %d", predicate.Type, n, amphoraL7ValueLimit)
			}
			if predicate.Value == "" || strings.ContainsAny(predicate.Value, "\r\n\x00") {
				return nil, fmt.Errorf("translated L7 %s value cannot be matched literally by Octavia", predicate.Type)
			}
		}
	}
	return variants, nil
}

// HTTPMatchPredicates builds the path, hostname, and header comparisons for a
// variant returned by ExpandHTTPMatch. It preserves predicate slot ordering.
func HTTPMatchPredicates(match RouteMatchSpec, variant HTTPMatchVariant) []HTTPMatchPredicate {
	predicates := pathPredicates(variant)
	if hostname := match.Hostname; hostname != "" {
		// Amphora compares HOST_NAME without case sensitivity. Ignore the
		// optional Host port while keeping wildcard label boundaries exact.
		value := regexp.QuoteMeta(hostname)
		if strings.HasPrefix(hostname, "*.") {
			value = "([^.]+\\.)+" + regexp.QuoteMeta(strings.TrimPrefix(hostname, "*."))
		}
		predicates = append(predicates, HTTPMatchPredicate{Slot: "host", Type: HTTPPredicateHostname,
			Comparison: HTTPCompareRegex, Value: "^" + value + "(:[0-9]+)?$"})
	}
	for index, header := range match.Headers {
		comparison, value := amphoraHeaderValue(header.Value)
		predicates = append(predicates, HTTPMatchPredicate{Slot: fmt.Sprintf("header-%d", index), Type: HTTPPredicateHeader,
			Comparison: comparison, HeaderName: amphoraHeaderName(header.Name), Value: value})
	}
	return predicates
}

// Long paths use ANDed expressions on the same request path. Every expression
// is anchored at its byte offset. Only an Exact match anchors the final byte.
func pathPredicates(variant HTTPMatchVariant) []HTTPMatchPredicate {
	path := variant.PathValue
	if len(path) <= amphoraL7ValueLimit && !strings.ContainsAny(path, "'\"#") {
		comparison := HTTPCompareEqual
		if variant.PathType == PathMatchPrefix {
			comparison = HTTPComparePrefix
		}
		return []HTTPMatchPredicate{{Slot: "path", Type: HTTPPredicatePath, Comparison: comparison, Value: path}}
	}

	var predicates []HTTPMatchPredicate
	for offset := 0; offset < len(path); {
		var expression strings.Builder
		expression.WriteByte('^')
		// POSIX ERE only guarantees repetition counts up to 255.
		expression.WriteString(strings.Repeat(".{255}", offset/posixRepeatLimit))
		if remainder := offset % posixRepeatLimit; remainder > 0 {
			fmt.Fprintf(&expression, ".{%d}", remainder)
		}
		for offset < len(path) {
			literal := amphoraRegexLiteral(path[offset : offset+1])
			if expression.Len()+len(literal)+1 > amphoraL7ValueLimit {
				break // Reserve space for the final Exact anchor.
			}
			expression.WriteString(literal)
			offset++
		}
		if offset == len(path) && variant.PathType == PathMatchExact {
			expression.WriteByte('$')
		}
		slot := "path"
		if len(predicates) > 0 {
			slot = fmt.Sprintf("path-%d", len(predicates))
		}
		predicates = append(predicates, HTTPMatchPredicate{Slot: slot, Type: HTTPPredicatePath,
			Comparison: HTTPCompareRegex, Value: expression.String()})
	}
	return predicates
}

// Octavia renders a header name directly inside the HAProxy sample fetch.
// Quoting a hash prevents it from starting a comment. Octavia's key grammar
// has no corresponding escape for an apostrophe.
func amphoraHeaderName(name string) string {
	for _, c := range name {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("!#$%&*+-.^_`|~", c) {
			continue
		}
		return ""
	}
	if strings.Contains(name, "#") {
		return "'" + name + "'"
	}
	return name
}

// For valid HTTP fields, HTAB is the only control character allowed in a
// value. Octavia escapes the space for HAProxy's argument parser. Quotes and
// comment characters need their own quoted segments in that argument.
var amphoraRegexLiterals = strings.NewReplacer(" ", "[ ]", "\t", "[[:cntrl:]]", "#", "'#'", "'", `"'"`, `"`, `'"'`)

func amphoraRegexLiteral(value string) string {
	return amphoraRegexLiterals.Replace(regexp.QuoteMeta(value))
}

// Octavia compares single tokens directly. Whitespace needs an anchored
// POSIX expression in the same rule so the API value needs no enclosing quotes.
func amphoraHeaderValue(value string) (HTTPComparison, string) {
	// req.hdr splits a comma-delimited field, and strips outer whitespace.
	if strings.Contains(value, ",") || strings.Trim(value, " \t") != value {
		return HTTPCompareEqual, ""
	}
	for _, c := range value {
		if c != '\t' && (c < ' ' || c > '~') {
			return HTTPCompareEqual, ""
		}
	}
	// Octavia 19 leaves a leading dash in the ACL options position.
	if strings.HasPrefix(value, "-") || strings.ContainsAny(value, " \t") {
		return HTTPCompareRegex, "^" + amphoraRegexLiteral(value) + "$"
	}
	if !strings.ContainsAny(value, "#'\"") {
		return HTTPCompareEqual, value
	}
	if !strings.ContainsAny(value, "\"$") {
		return HTTPCompareEqual, `"` + value + `"`
	}
	// Strong quotes preserve literal double quotes and dollar signs. Octavia
	// only accepts this form without whitespace and doubles backslashes before
	// rendering, which strong quotes would preserve twice.
	if !strings.ContainsAny(value, "'\\") {
		return HTTPCompareEqual, "'" + value + "'"
	}
	return HTTPCompareRegex, "^" + amphoraRegexLiteral(value) + "$"
}
