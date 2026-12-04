package updateprompt

import (
	"net/http"
	"strings"
)

// signalsDocument is the deprecation signals document as the client applies
// it: the API's entries for all consumers, and those of each endpoint
// deprecated on its own
type signalsDocument struct {
	responses []signalEntry
	// endpoints are the entries of each endpoint deprecated on their own,
	// which its calls use instead of responses
	endpoints map[endpointKey][]signalEntry
	// methodHosts are the methods and hosts of endpoints, so other calls skip
	// finding their route
	methodHosts map[endpointKey]bool
}

// rawSignalsDocument is the document as the Usage API sends it
type rawSignalsDocument struct {
	Responses []signalEntry `json:"responses"`
	Endpoints []struct {
		Method    string        `json:"method"`
		Host      string        `json:"host"`
		Route     string        `json:"route"`
		Responses []signalEntry `json:"responses"`
	} `json:"endpoints"`
}

// validDocument keeps what the client can apply from document. An endpoint
// listed twice keeps its first entries; one without a method, host or route
// is left out.
func validDocument(document rawSignalsDocument) *signalsDocument {
	valid := &signalsDocument{responses: validEntries(document.Responses)}
	for _, endpoint := range document.Endpoints {
		if endpoint.Method == "" || endpoint.Host == "" || endpoint.Route == "" {
			continue
		}
		key := newEndpointKey(endpoint.Method, endpoint.Host, endpoint.Route)
		if _, listed := valid.endpoints[key]; listed {
			continue
		}
		if valid.endpoints == nil {
			valid.endpoints = map[endpointKey][]signalEntry{}
			valid.methodHosts = map[endpointKey]bool{}
		}
		valid.endpoints[key] = validEntries(endpoint.Responses)
		valid.methodHosts[endpointKey{method: key.method, host: key.host}] = true
	}
	return valid
}

// validEntries keeps the entries for all consumers, without headers that
// can't or mustn't be set and without a status that isn't an error, so such
// an entry still replaces the ones before it
func validEntries(entries []signalEntry) []signalEntry {
	valid := make([]signalEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.AppliesTo != "ALL" {
			continue
		}
		if entry.Status < 400 || entry.Status > 599 {
			entry.Status, entry.Code = 0, ""
		}
		headers := make(map[string]string, len(entry.Headers))
		for name, value := range entry.Headers {
			if validHeaderName(name) && validHeaderValue(value) && !reservedHeaders[http.CanonicalHeaderKey(name)] {
				headers[name] = value
			}
		}
		entry.Headers = headers
		valid = append(valid, entry)
	}
	return valid
}

// reservedHeaders frame the response or the connection, or are your
// handler's own, so signals never set them
var reservedHeaders = map[string]bool{
	"Connection":        true,
	"Content-Encoding":  true,
	"Content-Length":    true,
	"Content-Type":      true,
	"Keep-Alive":        true,
	"Proxy-Connection":  true,
	"Set-Cookie":        true,
	"Te":                true,
	"Trailer":           true,
	"Transfer-Encoding": true,
	"Upgrade":           true,
}

// validHeaderName tells whether name is an HTTP token
func validHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for _, c := range []byte(name) {
		if c <= ' ' || c >= 0x7f || strings.IndexByte("\"(),/:;<=>?@[\\]{}", c) >= 0 {
			return false
		}
	}
	return true
}

// validHeaderValue tells whether value has no control characters
func validHeaderValue(value string) bool {
	for _, c := range []byte(value) {
		if (c < ' ' && c != '\t') || c == 0x7f {
			return false
		}
	}
	return true
}
