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
	"net/http"
	"strings"
	"testing"
)

func TestHTTPRedirectOriginBoundary(t *testing.T) {
	for _, test := range []struct {
		name   string
		prefix string
		code   int
		valid  bool
	}{
		{name: "HTTP default port", prefix: "http://target.example.test", code: 302, valid: true},
		{name: "HTTPS custom port", prefix: "https://target.example.test:8443", code: 301, valid: true},
		{name: "missing scheme", prefix: "//target.example.test", code: 302},
		{name: "unsupported scheme", prefix: "ftp://target.example.test", code: 302},
		{name: "credentials", prefix: "http://user@target.example.test", code: 302},
		{name: "path replacement", prefix: "http://target.example.test/path", code: 302},
		{name: "trailing slash", prefix: "http://target.example.test/", code: 302},
		{name: "query replacement", prefix: "http://target.example.test?x=1", code: 302},
		{name: "empty query", prefix: "http://target.example.test?", code: 302},
		{name: "fragment", prefix: "http://target.example.test#x", code: 302},
		{name: "empty fragment", prefix: "http://target.example.test#", code: 302},
		{name: "invalid port", prefix: "http://target.example.test:65536", code: 302},
		{name: "empty port", prefix: "http://target.example.test:", code: 302},
		{name: "configuration injection", prefix: "http://target.example.test\nif TRUE", code: 302},
		{name: "non ASCII", prefix: "http://目标.example.test", code: 302},
		{name: "URL storage boundary", prefix: "http://" + strings.Repeat("a", 248), code: 302, valid: true},
		{name: "URL storage overflow", prefix: "http://" + strings.Repeat("a", 249), code: 302},
		{name: "status outside scope", prefix: "http://target.example.test", code: http.StatusTemporaryRedirect},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := (HTTPRedirect{Prefix: test.prefix, StatusCode: test.code}).Validate()
			if (err == nil) != test.valid {
				t.Fatalf("Validate() = %v, want valid=%t", err, test.valid)
			}
		})
	}
}
