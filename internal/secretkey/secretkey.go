// Package secretkey decides from a configuration key's name whether its
// value is a secret (a password, key, token or credential). The config
// engine masks such values in every view, revision and job log; the
// settings catalog marks such settings as secrets.
//
// The test is on the key's words, not on substrings, so that "keepalive",
// "bypass" or "monkey" never count, and names whose last word says the value
// is about a secret rather than the secret itself ("password_format",
// "secret_file", "token_expiry", "max-password-errors") are left alone.
package secretkey

import (
	"strings"
	"unicode"
)

// Class is the kind of secret a key names.
type Class int

const (
	// None is not a secret.
	None Class = iota
	// Password covers passwords, secrets, tokens, credentials and
	// passphrases: any value is the secret.
	Password
	// Key covers names ending in "key" (provisioning_key, secret_key):
	// such settings often hold a path to a key file instead, which is not
	// a secret (see PathLike).
	Key
)

// strongWords make the last word a secret when it contains them
// ("md5secret", "vmsecret", "remotesecret", "mysqlpassword").
var strongWords = []string{"password", "passwd", "passphrase", "secret", "apikey", "credential", "requirepass", "masterauth"}

// finalWords are secrets as the last word.
var finalWords = map[string]bool{
	"pass": true, "pwd": true, "token": true, "psk": true, "cred": true, "creds": true,
	"ha1": true, "ha1b": true, "authtoken": true, "apitoken": true, "accesstoken": true,
}

// passFalse end in "pass" without being one.
var passFalse = map[string]bool{"bypass": true, "compass": true, "overpass": true, "surpass": true,
	"underpass": true, "multipass": true, "onepass": true, "twopass": true, "firstpass": true, "repass": true}

// valueWords after a secret word still name the secret, in another form
// (password_hash, secret_value, password_md5).
var valueWords = map[string]bool{"hash": true, "value": true, "md5": true, "digest": true, "hex": true,
	"b64": true, "base64": true, "plain": true, "plaintext": true, "raw": true, "encrypted": true, "string": true}

// meta are last words that make the value something about a secret, not
// the secret: a format, a file, a length, a lifetime, a name, a switch...
var meta = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`format fmt file files filename path paths dir directory folder
		type types mode modes column columns col avp field fields length len min max minimum maximum size bits
		policy policies algorithm algorithms algo alg cipher ciphers encoding charset
		expire expires expiry expiration expired age ttl timeout timeouts interval lifetime period delay duration
		enabled enable disabled disable required require optional prompt name names id ids index header headers
		param params parameter parameters attempts retries retry errors error count counter rounds iterations
		validation validate check checks store storage backend provider source method methods scheme hint
		regex regexp pattern seconds secs sec minutes mins hours days ms msec millis limit limits version cache
		prefix suffix delimiter separator label description desc comment title text message msg
		log logging debug level list table query sql command cmd script program exec helper env var variable
		endpoint host port address addr server location ref reference kind class flag flags option options
		support supported only allowed allow deny auto generation generate rotation rotate refresh renew reuse
		usage use used bucket rate window threshold set changed change reset lock locked lockout history
		strength complexity quality digits chars characters uppercase lowercase special
		passwords secrets tokens keys user username login account owner group realm`) {
		meta[w] = true
	}
}

// notKeyQualifier precede "key" in names that aren't secrets (database
// and map keys, public keys).
var notKeyQualifier = map[string]bool{"primary": true, "foreign": true, "sort": true, "partition": true,
	"unique": true, "index": true, "cache": true, "map": true, "hash": true, "lookup": true, "group": true,
	"public": true, "pub": true, "table": true, "row": true, "column": true, "shard": true, "routing": true,
	"hot": true, "kv": true, "dict": true, "json": true, "match": true, "search": true, "join": true,
	"composite": true, "natural": true, "surrogate": true, "idempotency": true, "dedup": true, "cert": true,
	"certificate": true, "host": true}

// keyWords are single-word secret keys.
var keyWords = map[string]bool{"privatekey": true, "secretkey": true, "authkey": true, "accesskey": true,
	"sharedkey": true, "apikey": true, "hsskey": true, "presharedkey": true, "encryptionkey": true, "signingkey": true}

// notSecretKeys are whole names (words joined) that read like secrets
// but aren't: systemd's credential directives name files and sources;
// app_voicemail's minpassword is a length and its externpass and
// externpassnotify are programs; freeDiameter's TLS_Cred names the
// certificate and key files.
var notSecretKeys = map[string]bool{"loadcredential": true, "loadcredentialencrypted": true,
	"importcredential": true, "setcredentialencrypted": true,
	"minpassword": true, "externpass": true, "externpassnotify": true, "tlscred": true}

// Words splits a key into lower-case words at punctuation and at
// lower-to-upper case changes: "tls-key-file-pass" → tls key file pass,
// "basicAuthPassword" → basic auth password, "outbound_auth/password" →
// outbound auth password.
func Words(key string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			out = append(out, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	rs := []rune(key)
	for i, r := range rs {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if unicode.IsUpper(r) && i > 0 && unicode.IsLower(rs[i-1]) {
				flush()
			}
			cur = append(cur, r)
		default:
			flush()
		}
	}
	flush()
	return out
}

// Classify returns the kind of secret key names.
func Classify(key string) Class {
	w := Words(key)
	if len(w) == 0 {
		return None
	}
	if notSecretKeys[strings.Join(w, "")] {
		return None
	}
	last := w[len(w)-1]
	for _, x := range w {
		if x == "expired" { // MariaDB connect-expired-password is a switch
			return None
		}
	}
	if meta[last] {
		return None
	}
	if finalWords[last] {
		return Password
	}
	for _, s := range strongWords {
		if strings.Contains(last, s) {
			return Password
		}
	}
	if strings.HasSuffix(last, "pass") && !passFalse[last] {
		return Password // dbpass, requirepass, mysql-pass
	}
	if keyWords[last] {
		return Key
	}
	if last == "key" && len(w) >= 2 && !notKeyQualifier[w[len(w)-2]] {
		return Key // hss_key, provisioning_key, secret_key, mask_key
	}
	if valueWords[last] && len(w) >= 2 {
		if c := Classify(strings.Join(w[:len(w)-1], "_")); c != None {
			return c // password_hash, secret_value
		}
	}
	return None
}

// Is reports whether key names a secret.
func Is(key string) bool { return Classify(key) != None }

// Excluded reports whether key's words say its value is about a secret
// but not one (password_format, max-password-errors, token-size), the
// test that corrects a setting wrongly marked secret by name alone.
func Excluded(key string) bool {
	w := Words(key)
	if len(w) == 0 {
		return false
	}
	for _, x := range w {
		if x == "expired" {
			return true
		}
	}
	return meta[w[len(w)-1]]
}

// PathLike reports whether v looks like a file path, which a Key-class
// setting holds instead of key material (private_key = /etc/tls/key.pem).
func PathLike(v string) bool {
	v = strings.Trim(v, `"'`)
	return strings.HasPrefix(v, "/") || strings.HasPrefix(v, "./") || strings.HasPrefix(v, "../") || strings.HasPrefix(v, "~/")
}

// NotAValue reports values that are never secrets whatever the key:
// switches and empty markers.
func NotAValue(v string) bool {
	switch strings.ToLower(strings.Trim(v, `"'`)) {
	case "yes", "no", "true", "false", "on", "off", "enabled", "disabled":
		return true
	}
	return false
}
