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
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Octavia stores redirect_prefix in a 255-character column. Restrict the
// normalized origin to ASCII so its byte length has the same bound.
const redirectPrefixLimit = 255

// Validate checks the origin replacement supported by the Amphora mapping.
// A path, query, or fragment would change the request beyond its origin.
func (r HTTPRedirect) Validate() error {
	prefix, err := url.Parse(r.Prefix)
	if err != nil || prefix.Hostname() == "" || prefix.Scheme != "http" && prefix.Scheme != "https" ||
		prefix.User != nil || prefix.Path != "" || prefix.RawQuery != "" || prefix.ForceQuery || prefix.Fragment != "" ||
		strings.ContainsAny(r.Prefix, " \\?#") || len(r.Prefix) > redirectPrefixLimit {
		return errors.New("redirect prefix must be an HTTP or HTTPS origin within the Octavia URL limit")
	}
	for _, c := range r.Prefix {
		if c < '!' || c > '~' {
			return errors.New("redirect prefix must contain only printable ASCII characters")
		}
	}
	if port := prefix.Port(); port != "" {
		value, err := strconv.Atoi(port)
		if err != nil || value < 1 || value > 65535 {
			return errors.New("redirect port must be within 1-65535")
		}
	} else if strings.HasSuffix(prefix.Host, ":") {
		return errors.New("redirect port must not be empty")
	}
	if r.StatusCode != http.StatusMovedPermanently && r.StatusCode != http.StatusFound {
		return errors.New("redirect status code must be 301 or 302")
	}
	return nil
}
