package admin

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Access checks the token Cloudflare Access adds to every request it lets through to /admin
// (the Cf-Access-Jwt-Assertion header). Cloudflare asks for the login; this check makes sure
// a request that reached the server some other way, without a valid token, is refused.
//
// The token is a JWT signed with RS256 by the team's keys, which are published at
// <team domain>/cdn-cgi/access/certs. It must be for this application (AUD), from this team
// (iss) and not expired.
type Access struct {
	TeamDomain string // e.g. "https://myteam.cloudflareaccess.com"
	AUD        string // the application's Audience (AUD) tag
	HTTP       *http.Client

	now func() time.Time

	mu      sync.Mutex
	keys    map[string]*rsa.PublicKey // by key ID
	fetched time.Time                 // when keys were last fetched
}

// NewAccess returns a check for the team (its name, "myteam", or its domain,
// "myteam.cloudflareaccess.com") and the application's AUD tag.
func NewAccess(team, aud string, client *http.Client) *Access {
	domain := strings.TrimSuffix(strings.TrimPrefix(team, "https://"), "/")
	if !strings.Contains(domain, ".") {
		domain += ".cloudflareaccess.com"
	}
	return &Access{TeamDomain: "https://" + domain, AUD: aud, HTTP: client, now: time.Now}
}

const (
	// leeway allows for clocks a little apart.
	leeway = time.Minute
	// refetchAfter limits how often the keys are fetched for a token with an unknown key ID,
	// so made-up tokens can't make the server ask Cloudflare again and again.
	refetchAfter = time.Minute
	// keysMaxAge is how long fetched keys are used before they are fetched again: Cloudflare
	// rotates them every few weeks.
	keysMaxAge = 24 * time.Hour
)

var errNoToken = errors.New("no Cloudflare Access token")

// claims are the parts of the token that are checked.
type claims struct {
	AUD   audience `json:"aud"`
	Iss   string   `json:"iss"`
	Exp   int64    `json:"exp"`
	Nbf   int64    `json:"nbf"`
	Email string   `json:"email"`
}

// audience is "aud", which is a list or a single string.
type audience []string

func (a *audience) UnmarshalJSON(b []byte) error {
	var one string
	if json.Unmarshal(b, &one) == nil {
		*a = audience{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	*a = many
	return nil
}

// Check returns the email of the person a request's token was issued to, or an error if the
// request has no valid token.
func (a *Access) Check(r *http.Request) (email string, err error) {
	token := r.Header.Get("Cf-Access-Jwt-Assertion")
	if token == "" {
		return "", errNoToken
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", errors.New("token is not a JWT")
	}
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := decodePart(parts[0], &header); err != nil {
		return "", fmt.Errorf("token header: %w", err)
	}
	if header.Alg != "RS256" {
		return "", fmt.Errorf("token signed with %q, want RS256", header.Alg)
	}
	key, err := a.key(header.Kid)
	if err != nil {
		return "", err
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return "", fmt.Errorf("token signature: %w", err)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], sig); err != nil {
		return "", errors.New("token signature is not valid")
	}
	var c claims
	if err := decodePart(parts[1], &c); err != nil {
		return "", fmt.Errorf("token claims: %w", err)
	}
	now := a.now()
	switch {
	case !contains(c.AUD, a.AUD):
		return "", errors.New("token is for another application")
	case c.Iss != a.TeamDomain:
		return "", fmt.Errorf("token issued by %q, want %q", c.Iss, a.TeamDomain)
	case c.Exp == 0 || now.After(time.Unix(c.Exp, 0).Add(leeway)):
		return "", errors.New("token expired")
	case c.Nbf != 0 && now.Before(time.Unix(c.Nbf, 0).Add(-leeway)):
		return "", errors.New("token not valid yet")
	}
	return c.Email, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func decodePart(part string, v any) error {
	raw, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

// key returns the public key with the given ID, fetching the team's keys if they are old or
// don't have it (at most once per refetchAfter).
func (a *Access) key(kid string) (*rsa.PublicKey, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	key, ok := a.keys[kid]
	stale := now.Sub(a.fetched) > keysMaxAge
	if (!ok || stale) && now.Sub(a.fetched) > refetchAfter {
		keys, err := a.fetchKeys()
		a.fetched = now
		if err != nil {
			if ok {
				return key, nil // keep using the old keys while Cloudflare can't be reached
			}
			return nil, fmt.Errorf("fetching Cloudflare Access keys: %w", err)
		}
		a.keys = keys
		key, ok = keys[kid]
	}
	if !ok {
		return nil, fmt.Errorf("token signed with unknown key %q", kid)
	}
	return key, nil
}

// fetchKeys gets the team's RSA keys (a JSON Web Key Set). a.mu must be held.
func (a *Access) fetchKeys() (map[string]*rsa.PublicKey, error) {
	resp, err := a.HTTP.Get(a.TeamDomain + "/cdn-cgi/access/certs")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(resp.Status)
	}
	var set struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&set); err != nil {
		return nil, err
	}
	keys := map[string]*rsa.PublicKey{}
	for _, k := range set.Keys {
		if k.Kty != "RSA" {
			continue
		}
		n, errN := base64.RawURLEncoding.DecodeString(k.N)
		e, errE := base64.RawURLEncoding.DecodeString(k.E)
		if errN != nil || errE != nil || len(e) == 0 || len(e) > 4 {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}
	if len(keys) == 0 {
		return nil, errors.New("no RSA keys in the key set")
	}
	return keys, nil
}
