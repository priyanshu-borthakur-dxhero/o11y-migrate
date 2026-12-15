package report

import (
	"net/url"
	"regexp"
	"strings"
)

const masked = "***"

var (
	emailRe   = regexp.MustCompile(`^[^@\s/]+@[^@\s/]+$`)
	safeSegRe = regexp.MustCompile(`^[A-Za-z0-9._~-]{1,40}$`)
	alnumRe   = regexp.MustCompile(`^[A-Za-z0-9]+$`)
)

// tokenPrefixes are well-known credential prefixes.
var tokenPrefixes = []string{"NRAK-", "NRII-", "NRJS-", "xoxb-", "xoxp-", "xoxa-", "xapp-", "ghp_", "gho_", "github_pat_", "sk-", "AKIA", "eyJ"}

// looksLikeToken reports whether s resembles a credential: a known prefix, a
// long mixed letter/digit string, or a very long alphanumeric run.
func looksLikeToken(s string) bool {
	if s == "" || strings.ContainsAny(s, " \t\r\n") {
		return false
	}
	for _, p := range tokenPrefixes {
		if strings.HasPrefix(s, p) && len(s) >= len(p)+6 {
			return true
		}
	}
	if len(s) < 20 {
		return false
	}
	var letters, digits bool
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			digits = true
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			letters = true
		}
	}
	if letters && digits {
		return true
	}
	return len(s) >= 32 && alnumRe.MatchString(s)
}

// MaskAddress makes a notification address safe to print. A URL keeps only its
// scheme, host and first path segment (query string, fragment, user info and
// any further path, where webhook tokens live, are replaced by "***"). A
// string that looks like a token (for example a PagerDuty routing key) is
// replaced entirely. E-mail addresses and plain names are returned unchanged.
func MaskAddress(addr string) string {
	a := strings.TrimSpace(addr)
	if a == "" {
		return ""
	}
	if strings.Contains(a, "://") {
		u, err := url.Parse(a)
		if err != nil || u.Host == "" {
			return masked
		}
		return maskURL(u)
	}
	if emailRe.MatchString(a) {
		return a
	}
	// Scheme-less "host/path?query" forms.
	if strings.ContainsAny(a, "/?") && !strings.ContainsAny(a, " \t") {
		if u, err := url.Parse("https://" + a); err == nil && u.Host != "" {
			m := maskURL(u)
			return strings.TrimPrefix(m, "https://")
		}
		return masked
	}
	if looksLikeToken(a) {
		return masked
	}
	return a
}

func maskURL(u *url.URL) string {
	var b strings.Builder
	b.WriteString(strings.ToLower(u.Scheme))
	b.WriteString("://")
	b.WriteString(u.Host) // excludes user info
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(segs) > 0 && segs[0] != "" {
		b.WriteByte('/')
		if safeSegRe.MatchString(segs[0]) && !looksLikeToken(segs[0]) {
			b.WriteString(segs[0])
		} else {
			b.WriteString(masked)
		}
		if len(segs) > 1 {
			b.WriteString("/" + masked)
		}
	}
	if u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		b.WriteString("?" + masked)
	}
	return b.String()
}
