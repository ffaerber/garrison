package secrets

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// APIKeyPrefix starts the name of an API key among a unit's secrets:
// apikey-<name>, whose value is an APIKey as JSON. The deployer gives them
// to the agent service, whose internet proxy adds the key to the requests
// an agent sends to http://<name>.key.garrison/<path>, for the agents a
// unit's apikeys.yaml names, and only to the key's own site: the agent
// works with the service, and never sees the key (docs/ideas.md, from
// OpenShell's placeholders).
const APIKeyPrefix = "apikey-"

// APIKeyName is what an API key may be called.
var APIKeyName = LoginName

// APIKey is a key for a service's API.
type APIKey struct {
	Site   string `json:"site"`   // https://api.garrison.example.com: where requests with it go
	Header string `json:"header"` // the header it is sent in, e.g. Authorization
	Value  string `json:"value"`  // the header's value, e.g. Bearer <token>
}

// Host is the key's site's host, lower case.
func (k APIKey) Host() string {
	u, err := url.Parse(k.Site)
	if err != nil || u.Scheme != "https" || u.Path != "" && u.Path != "/" {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// NewAPIKey is the secret's value for a key sent in header to site.
func NewAPIKey(site, header, value string) (string, error) {
	k := APIKey{Site: strings.TrimRight(strings.TrimSpace(site), "/"), Header: http.CanonicalHeaderKey(strings.TrimSpace(header)), Value: strings.TrimSpace(value)}
	if k.Header == "" {
		k.Header = "Authorization"
	}
	if _, err := ParseAPIKey(mustJSON(k)); err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return mustJSON(k), nil
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// ParseAPIKey reads an API key's secret.
func ParseAPIKey(value string) (APIKey, error) {
	var k APIKey
	if err := json.Unmarshal([]byte(value), &k); err != nil || k.Host() == "" || k.Value == "" ||
		k.Header == "" || strings.ContainsAny(k.Header, " :\r\n") || strings.ContainsAny(k.Value, "\r\n") {
		return APIKey{}, fmt.Errorf("not an API key: it needs site (https://host), header and value")
	}
	switch strings.ToLower(k.Header) {
	case "host", "cookie", "content-length", "transfer-encoding", "connection":
		return APIKey{}, fmt.Errorf("not an API key: %s is no header for a key", k.Header)
	}
	return k, nil
}
