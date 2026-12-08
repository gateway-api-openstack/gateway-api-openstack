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
	amphoraL7ValueLimit         = 255
	amphoraPolicyPredicateLimit = 50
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
			if n := utf8.RuneCountInString(predicate.HeaderName); n > amphoraL7ValueLimit {
				return nil, fmt.Errorf("translated L7 header name has %d characters, Octavia limit is %d", n, amphoraL7ValueLimit)
			}
			if n := utf8.RuneCountInString(predicate.Value); n > amphoraL7ValueLimit {
				return nil, fmt.Errorf("translated L7 %s value has %d characters, Octavia limit is %d", predicate.Type, n, amphoraL7ValueLimit)
			}
			if predicate.Value == "" || strings.ContainsAny(predicate.Value, "\r\n\x00") || strings.ContainsAny(predicate.HeaderName, "\r\n\x00") {
				return nil, fmt.Errorf("translated L7 %s match contains an empty value or a prohibited character", predicate.Type)
			}
		}
	}
	return variants, nil
}

// HTTPMatchPredicates builds the path, hostname, and header comparisons for a
// variant returned by ExpandHTTPMatch. It preserves predicate slot ordering.
func HTTPMatchPredicates(match RouteMatchSpec, variant HTTPMatchVariant) []HTTPMatchPredicate {
	comparison := HTTPCompareEqual
	if variant.PathType == PathMatchPrefix {
		comparison = HTTPComparePrefix
	}
	predicates := []HTTPMatchPredicate{{Slot: "path", Type: HTTPPredicatePath, Comparison: comparison, Value: variant.PathValue}}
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
		predicates = append(predicates, HTTPMatchPredicate{Slot: fmt.Sprintf("header-%d", index), Type: HTTPPredicateHeader,
			Comparison: HTTPCompareEqual, HeaderName: header.Name, Value: header.Value})
	}
	return predicates
}
