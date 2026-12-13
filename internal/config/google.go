package config

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"idxr/internal/safetext"
)

// Google is the Google account idxr google copies documents from, and the
// OAuth client it asks with. Both values are public: the client secret and
// the refresh token are not settings and are kept in the keyring.
type Google struct {
	// ClientID is the ID of the user's own OAuth client, which ends in
	// GoogleClientSuffix.
	ClientID string `json:"client_id"`
	// Account is the account the consent was given for, one bare address.
	Account string `json:"account"`
}

// GoogleClientSuffix ends every Google OAuth client ID.
const GoogleClientSuffix = ".apps.googleusercontent.com"

// The keyring accounts of the Google grant start with these, followed by
// the account's address. They are always under idxr's own service.
const (
	googleSecretPrefix = "google-client-secret:"
	googleTokenPrefix  = "google-refresh-token:"
)

// googleClientID is the form of a client ID: a name of letters, digits,
// dots, dashes, and underscores, then the suffix. The ID is sent in a URL
// and shown on screen, so it holds nothing else.
var googleClientID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,199}\.apps\.googleusercontent\.com$`)

// CheckGoogleClientID rejects anything that is not an OAuth client ID.
func CheckGoogleClientID(s string) error {
	if googleClientID.MatchString(s) {
		return nil
	}
	return fmt.Errorf("%s is not an OAuth client ID: it ends in %s",
		strconv.Quote(safetext.Truncate(s, 80)), GoogleClientSuffix)
}

// GoogleSecretAccount is the keyring account that holds the OAuth client
// secret used for account.
func GoogleSecretAccount(account string) string {
	return googleSecretPrefix + strings.ToLower(account)
}

// GoogleTokenAccount is the keyring account that holds the refresh token of
// account.
func GoogleTokenAccount(account string) string {
	return googleTokenPrefix + strings.ToLower(account)
}

// Set reports whether the Google account is configured. Whether the grant is
// in the keyring is not looked at here.
func (g Google) Set() bool { return g.ClientID != "" && g.Account != "" }

// normalize checks the Google settings. An empty section is not set; a
// section with one value of the pair is refused, naming the missing one. It
// does not read the keyring.
func (g *Google) normalize() error {
	g.ClientID = strings.TrimSpace(g.ClientID)
	g.Account = strings.TrimSpace(g.Account)
	if g.ClientID != "" {
		if err := CheckGoogleClientID(g.ClientID); err != nil {
			return fmt.Errorf("google.client_id %w", err)
		}
	}
	if g.Account != "" {
		if err := CheckAddress(g.Account); err != nil {
			return fmt.Errorf("google.account %s", sentenceTail(err))
		}
	}
	switch {
	case g.ClientID != "" && g.Account == "":
		return errors.New("google.account is not set, and google.client_id is; give both, or neither. idxr google setup records both")
	case g.ClientID == "" && g.Account != "":
		return errors.New("google.client_id is not set, and google.account is; give both, or neither. idxr google setup records both")
	}
	return nil
}
