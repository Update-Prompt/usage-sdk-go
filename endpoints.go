package updateprompt

import (
	"net/http"
	"strings"
)

// endpointKey names an endpoint in the deprecation signals: its method in
// upper case, its host in lower case and its route as Update Prompt stores it
type endpointKey struct {
	method, host, route string
}

// newEndpointKey returns the key of an endpoint, so method and host match in
// any case and the route without a trailing slash
func newEndpointKey(method, host, route string) endpointKey {
	return endpointKey{method: strings.ToUpper(method), host: strings.ToLower(host), route: storedRoute(route)}
}

// endpointKeyOf returns the key of the endpoint r calls, with the route it is
// reported with: [Options.Route], else template, else the raw path with its
// ids as {id}
func (client *Client) endpointKeyOf(r *http.Request, template string) endpointKey {
	route := ""
	if client.route != nil {
		route = client.route(r)
	}
	if route == "" {
		route = template
	}
	if route == "" {
		route = idsAsPlaceholders(r.URL.EscapedPath())
	}
	return newEndpointKey(r.Method, r.Host, route)
}

// storedRoute returns route as Update Prompt stores it: without the query
// string, starting with / and without trailing /
func storedRoute(route string) string {
	route, _, _ = strings.Cut(route, "#")
	route, _, _ = strings.Cut(route, "?")
	if !strings.HasPrefix(route, "/") {
		route = "/" + route
	}
	if trimmed := strings.TrimRight(route, "/"); trimmed != "" {
		return trimmed
	}
	return "/"
}

// minHexIDLength is how long a run of hex digits must be to count as an id,
// so words such as "cafe" stay as they are
const minHexIDLength = 16

// idsAsPlaceholders replaces each segment of path that is an id with {id},
// as Update Prompt does with a raw path
func idsAsPlaceholders(path string) string {
	path, _, _ = strings.Cut(path, "?")
	segments := strings.Split(path, "/")
	for i, segment := range segments {
		if isID(segment) {
			segments[i] = "{id}"
		}
	}
	return strings.Join(segments, "/")
}

// isID tells whether a path segment is an id: digits only, a UUID, or 16 or
// more hex digits, in either case
func isID(segment string) bool {
	if segment == "" {
		return false
	}
	if isUUID(segment) {
		return true
	}
	digitsOnly := true
	for _, c := range []byte(segment) {
		if !isHexDigit(c) {
			return false
		}
		if c > '9' {
			digitsOnly = false
		}
	}
	return digitsOnly || len(segment) >= minHexIDLength
}

// isUUID tells whether segment is a UUID: 8-4-4-4-12 hex digits
func isUUID(segment string) bool {
	if len(segment) != 36 {
		return false
	}
	for i, c := range []byte(segment) {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !isHexDigit(c) {
				return false
			}
		}
	}
	return true
}

func isHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}
