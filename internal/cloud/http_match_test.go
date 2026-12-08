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
	"fmt"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// Gateway API v1.6.1 permits 1024-character paths, 256-character header names,
// 4096-character header values, and 253-character hostnames. Octavia 19.0.0's
// L7 API accepts 255 characters after translation. These cases are concrete
// gaps in the selected mapping, not a claim that every alternative needs a new
// API. In particular, the hostname overhead belongs to this regex mapping.
func TestHTTPMatchRepresentationLimits(t *testing.T) {
	for _, test := range []struct {
		name         string
		change       func(*RouteMatchSpec)
		wantError    bool
		wantVariants int
		wantLongest  int
	}{
		{name: "exact path at limit", change: func(m *RouteMatchSpec) { m.PathValue = "/" + strings.Repeat("a", 254) }, wantVariants: 1, wantLongest: 255},
		{name: "exact path above limit", change: func(m *RouteMatchSpec) { m.PathValue = "/" + strings.Repeat("a", 255) }, wantError: true},
		{name: "Gateway API maximum path", change: func(m *RouteMatchSpec) { m.PathValue = "/" + strings.Repeat("a", 1023) }, wantError: true},
		{name: "prefix suffix at limit", change: func(m *RouteMatchSpec) {
			m.PathType, m.PathValue = PathMatchPrefix, "/"+strings.Repeat("a", 253)
		}, wantVariants: 2, wantLongest: 255},
		{name: "prefix suffix above limit", change: func(m *RouteMatchSpec) {
			m.PathType, m.PathValue = PathMatchPrefix, "/"+strings.Repeat("a", 254)
		}, wantError: true},
		{name: "prefix trims trailing slash before expansion", change: func(m *RouteMatchSpec) {
			m.PathType, m.PathValue = PathMatchPrefix, "/"+strings.Repeat("a", 253)+"/"
		}, wantVariants: 2, wantLongest: 255},
		{name: "escaped URL stays encoded", change: func(m *RouteMatchSpec) { m.PathValue = "/" + strings.Repeat("%41", 85) }, wantError: true},
		{name: "header name at limit", change: func(m *RouteMatchSpec) {
			m.Headers = []HeaderMatch{{Name: strings.Repeat("a", 255), Value: "value"}}
		}, wantVariants: 1, wantLongest: 255},
		{name: "Gateway API maximum header name", change: func(m *RouteMatchSpec) {
			m.Headers = []HeaderMatch{{Name: strings.Repeat("a", 256), Value: "value"}}
		}, wantError: true},
		{name: "header value at limit", change: func(m *RouteMatchSpec) {
			m.Headers = []HeaderMatch{{Name: "x-value", Value: strings.Repeat("a", 255)}}
		}, wantVariants: 1, wantLongest: 255},
		{name: "header value above limit", change: func(m *RouteMatchSpec) {
			m.Headers = []HeaderMatch{{Name: "x-value", Value: strings.Repeat("a", 256)}}
		}, wantError: true},
		{name: "Gateway API maximum header value", change: func(m *RouteMatchSpec) {
			m.Headers = []HeaderMatch{{Name: "x-value", Value: strings.Repeat("a", 4096)}}
		}, wantError: true},
		{name: "value length counts characters", change: func(m *RouteMatchSpec) {
			m.Headers = []HeaderMatch{{Name: "x-value", Value: strings.Repeat("é", 255)}}
		}, wantVariants: 1, wantLongest: 255},
		{name: "exact hostname expression at limit", change: func(m *RouteMatchSpec) { m.Hostname = l7LimitHostname(48) }, wantVariants: 1, wantLongest: 255},
		{name: "exact hostname expression above limit", change: func(m *RouteMatchSpec) { m.Hostname = l7LimitHostname(49) }, wantError: true},
		{name: "Gateway API maximum hostname", change: func(m *RouteMatchSpec) { m.Hostname = l7LimitHostname(61) }, wantError: true},
		{name: "wildcard hostname expression at limit", change: func(m *RouteMatchSpec) { m.Hostname = "*." + l7LimitHostname(38) }, wantVariants: 1, wantLongest: 255},
		{name: "wildcard hostname expression above limit", change: func(m *RouteMatchSpec) { m.Hostname = "*." + l7LimitHostname(39) }, wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			match := RouteMatchSpec{Listener: ListenerKey{Protocol: HTTPProtocol, Port: 80}, PathType: PathMatchExact, PathValue: "/"}
			test.change(&match)
			variants, err := ExpandHTTPMatch(match)
			if test.wantError {
				if err == nil || len(variants) != 0 {
					t.Fatalf("unrepresentable match produced variants=%v error=%v", variants, err)
				}
				return
			}
			if err != nil || len(variants) != test.wantVariants {
				t.Fatalf("variants=%v error=%v, want %d variants", variants, err, test.wantVariants)
			}
			longest := 0
			for _, variant := range variants {
				for _, predicate := range HTTPMatchPredicates(match, variant) {
					longest = max(longest, utf8.RuneCountInString(predicate.Value), utf8.RuneCountInString(predicate.HeaderName))
				}
			}
			if longest != test.wantLongest {
				t.Fatalf("longest translated field=%d, want %d", longest, test.wantLongest)
			}
		})
	}
}

func l7LimitHostname(lastLabelLength int) string {
	return strings.Join([]string{strings.Repeat("a", 63), strings.Repeat("b", 63), strings.Repeat("c", 63), strings.Repeat("d", lastLabelLength)}, ".")
}

func TestL7LimitDiagnosticDescribesTranslatedField(t *testing.T) {
	for _, tc := range []struct {
		header HeaderMatch
		want   string
	}{
		{HeaderMatch{Name: strings.Repeat("a", 256), Value: "private"}, "header name has 256 characters"},
		{HeaderMatch{Name: "x-private", Value: strings.Repeat("a", 256)}, "translated L7 HEADER value has 256 characters"},
	} {
		match := RouteMatchSpec{Listener: ListenerKey{Protocol: HTTPProtocol, Port: 80}, PathType: PathMatchExact, PathValue: "/", Headers: []HeaderMatch{tc.header}}
		_, err := ExpandHTTPMatch(match)
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "limit is 255") ||
			strings.Contains(err.Error(), tc.header.Name) || strings.Contains(err.Error(), tc.header.Value) {
			t.Fatalf("unexpected or unredacted L7 diagnostic: %v", err)
		}
	}
}

func TestHTTPMatchPredicateCount(t *testing.T) {
	for _, test := range []struct {
		name      string
		headers   int
		wantCount int
		wantError bool
	}{
		// One Core match allows at most 16 headers. Host and path raise this
		// to 18 predicates, below Octavia's limit of 50. Match alternatives
		// become separate policies rather than adding to this count.
		{name: "maximum Core headers", headers: 16, wantCount: 18},
		// These direct cloud models exercise the defensive API boundary,
		// not additional inputs accepted by the Gateway API CRD.
		{name: "provider limit", headers: 48, wantCount: 50},
		{name: "above provider limit", headers: 49, wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			match := RouteMatchSpec{Listener: ListenerKey{Protocol: HTTPProtocol, Port: 80}, Hostname: "example.test", PathType: PathMatchPrefix, PathValue: "/api"}
			for i := range test.headers {
				match.Headers = append(match.Headers, HeaderMatch{Name: fmt.Sprintf("x-match-%d", i), Value: "value"})
			}
			variants, err := ExpandHTTPMatch(match)
			if test.wantError {
				if err == nil || len(variants) != 0 {
					t.Fatalf("excess predicates produced variants=%v error=%v", variants, err)
				}
				return
			}
			if err != nil || len(variants) != 2 {
				t.Fatalf("variants=%v error=%v", variants, err)
			}
			for _, variant := range variants {
				if count := len(HTTPMatchPredicates(match, variant)); count != test.wantCount {
					t.Fatalf("predicates per policy=%d, want %d", count, test.wantCount)
				}
			}
		})
	}
}

func TestHTTPMatchExpansionPreservesInputAndPredicateSlots(t *testing.T) {
	match := RouteMatchSpec{
		Listener: ListenerKey{Protocol: HTTPProtocol, Port: 80}, Hostname: "*.example.test", PathType: PathMatchPrefix, PathValue: "/api/",
		Headers: []HeaderMatch{{Name: "x-stage", Value: "blue"}},
	}
	before := match
	before.Headers = append([]HeaderMatch(nil), match.Headers...)
	variants, err := ExpandHTTPMatch(match)
	if err != nil {
		t.Fatal(err)
	}
	want := []HTTPMatchVariant{
		{Variant: "exact", PathType: PathMatchExact, PathValue: "/api"},
		{Variant: "prefix", PathType: PathMatchPrefix, PathValue: "/api/"},
	}
	if !reflect.DeepEqual(variants, want) || !reflect.DeepEqual(match, before) {
		t.Fatalf("variants=%v input=%#v", variants, match)
	}
	for _, variant := range variants {
		predicates := HTTPMatchPredicates(match, variant)
		if len(predicates) != 3 || predicates[0].Slot != "path" || predicates[1].Slot != "host" || predicates[2].Slot != "header-0" {
			t.Fatalf("predicate slots changed: %#v", predicates)
		}
	}
}
