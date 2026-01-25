package nodebb

import (
	"bufio"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// LoadNetscapeCookies loads a Netscape-format cookies.txt and inserts matching cookies into a jar.
// You must pass the NodeBB base URL so we can attach cookies to the right host.
func LoadNetscapeCookies(baseURL string, cookieFile string) (http.CookieJar, error) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, err
	}
	if u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("base url must include scheme and host")
	}

	jar, _ := cookiejar.New(nil)

	f, err := os.Open(cookieFile)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		// Netscape format:
		// domain \t flag \t path \t secure \t expiration \t name \t value
		parts := strings.Split(line, "\t")
		if len(parts) < 7 {
			continue
		}

		domain := parts[0]
		path := parts[2]
		secureStr := parts[3]
		expStr := parts[4]
		name := parts[5]
		value := parts[6]

		secure := strings.EqualFold(secureStr, "TRUE")

		// Domain matching: cookie domain may start with "."
		// We will only add cookies that plausibly match the NodeBB host.
		host := u.Hostname()
		d := strings.TrimPrefix(domain, ".")
		if d != host && !strings.HasSuffix(host, "."+d) {
			continue
		}

		var expires time.Time
		if expStr != "" {
			if sec, err := strconv.ParseInt(expStr, 10, 64); err == nil && sec > 0 {
				expires = time.Unix(sec, 0)
			}
		}

		c := &http.Cookie{
			Name:     name,
			Value:    value,
			Path:     path,
			Domain:   domain,
			Secure:   secure,
			HttpOnly: false, // not known from file
		}
		if !expires.IsZero() {
			c.Expires = expires
		}

		jar.SetCookies(u, []*http.Cookie{c})
	}

	if err := sc.Err(); err != nil {
		return nil, err
	}
	return jar, nil
}
