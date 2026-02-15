package nodebb

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type User struct {
	UID      int    `json:"uid"`
	Username string `json:"username"`
	Userslug string `json:"userslug"`
}

func IndexUsersByUsername(users []User) map[string]int {
	m := make(map[string]int, len(users))
	for _, u := range users {
		if u.Username == "" || u.UID <= 0 {
			continue
		}
		m[u.Username] = u.UID
	}
	return m
}

func ParseAuthorMapping(s string) (map[string]string, error) {
	out := map[string]string{}
	s = strings.TrimSpace(s)
	if s == "" {
		return out, nil
	}
	pairs := strings.Split(s, ",")
	for _, p := range pairs {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		kv := strings.SplitN(p, "=", 2)
		if len(kv) != 2 {
			return nil, fmt.Errorf("bad pair %q (expected old=new)", p)
		}
		old := strings.TrimSpace(kv[0])
		newV := strings.TrimSpace(kv[1])
		if old == "" || newV == "" {
			return nil, fmt.Errorf("bad pair %q (empty old/new)", p)
		}
		out[old] = newV
	}
	return out, nil
}

type Topic struct {
	TID   int         `json:"tid"`
	Title string      `json:"title"`
	Posts []TopicPost `json:"posts"`
}

type TopicPost struct {
	PID     int    `json:"pid"`
	Content string `json:"content"` // often HTML rendered
	// Some NodeBB installs also include raw content; keep it optional:
	ContentRaw  string `json:"contentRaw"`
	ContentRaw2 string `json:"content_raw"`
}

type ReassignPlan struct {
	// target uid -> pids
	ChangesByUID   map[int][]int
	UnknownAuthors []string
}

// Matches either markdown "**Original author:** nick" or HTML "<strong>Original author:</strong> nick"
var (
	reOriginalAuthorMD   = regexp.MustCompile(`\*\*Oryginalny\s+autor:\*\*\s*([^\r\n<]+)`)
	reOriginalAuthorHTML = regexp.MustCompile(`(?i)<strong>\s*Oryginalny\s+autor:\s*</strong>\s*([^<\r\n]+)`)
)

// ExtractOriginalAuthor tries all known fields/patterns and returns the nick if present.
func ExtractOriginalAuthor(p TopicPost) (string, bool) {
	candidates := []string{p.ContentRaw, p.ContentRaw2, p.Content}
	for _, c := range candidates {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if m := reOriginalAuthorMD.FindStringSubmatch(c); len(m) == 2 {
			return strings.TrimSpace(m[1]), true
		}
		if m := reOriginalAuthorHTML.FindStringSubmatch(c); len(m) == 2 {
			return strings.TrimSpace(m[1]), true
		}
		// Fallback: cheap contains + split (handles small variations)
		if idx := strings.Index(c, "Oryginalny autor:"); idx >= 0 {
			rest := c[idx+len("Oryginalny autor:"):]
			rest = strings.TrimLeft(rest, " \t")
			rest = strings.Split(rest, "\n")[0]
			rest = strings.Split(rest, "\r")[0]
			rest = strings.Split(rest, "<")[0]
			rest = strings.TrimSpace(rest)
			if rest != "" {
				return rest, true
			}
		}
	}
	return "", false
}

func BuildReassignPlan(posts []TopicPost, usernameToUID map[string]int, authorMap map[string]string) ReassignPlan {
	changes := make(map[int][]int)
	unknownSet := map[string]struct{}{}

	for _, p := range posts {
		if p.PID <= 0 {
			continue
		}
		author, ok := ExtractOriginalAuthor(p)
		if !ok || author == "" {
			continue
		}

		if mapped, ok := authorMap[author]; ok && strings.TrimSpace(mapped) != "" {
			author = strings.TrimSpace(mapped)
		}

		uid, ok := usernameToUID[author]
		if !ok || uid <= 0 {
			unknownSet[author] = struct{}{}
			continue
		}

		changes[uid] = append(changes[uid], p.PID)
	}

	unknown := make([]string, 0, len(unknownSet))
	for a := range unknownSet {
		unknown = append(unknown, a)
	}
	sort.Strings(unknown)

	// Deduplicate/sort pids per uid for nicer output + stable calls
	for uid := range changes {
		sort.Ints(changes[uid])
		changes[uid] = dedupeInts(changes[uid])
	}

	return ReassignPlan{
		ChangesByUID:   changes,
		UnknownAuthors: unknown,
	}
}

func dedupeInts(in []int) []int {
	if len(in) <= 1 {
		return in
	}
	out := make([]int, 0, len(in))
	prev := strconv.Itoa(in[0]) // tiny trick to avoid extra bool; doesn’t matter
	_ = prev
	last := in[0] - 1
	for _, v := range in {
		if v == last {
			continue
		}
		out = append(out, v)
		last = v
	}
	return out
}

func PIDsWithOriginalAuthorMarker(posts []TopicPost) []int {
	out := make([]int, 0, len(posts))
	for _, p := range posts {
		if p.PID <= 0 {
			continue
		}
		if _, ok := ExtractOriginalAuthor(p); ok {
			out = append(out, p.PID)
		}
	}
	sort.Ints(out)
	out = dedupeInts(out)
	return out
}

var (
	// Match a whole line containing the marker in markdown
	reMarkerLineMD = regexp.MustCompile(`(?im)^[ \t]*\*\*\s*Oryginalny\s+autor:\s*\*\*[^\r\n]*\r?\n?`)

	// Match a whole line containing the marker in HTML
	reMarkerLineHTML = regexp.MustCompile(`(?im)^[ \t]*<strong>\s*Oryginalny\s+autor:\s*</strong>[^\r\n]*\r?\n?`)
)

func StripOriginalAuthorLine(content string) (string, bool) {
	orig := content

	// Remove marker lines
	content = reMarkerLineMD.ReplaceAllString(content, "")
	content = reMarkerLineHTML.ReplaceAllString(content, "")

	// Clean up excessive blank lines (keep max 2 in a row)
	content = normalizeBlankLines(content)

	content = strings.TrimSpace(content)
	if content != "" {
		content += "\n"
	}

	return content, content != orig
}

func normalizeBlankLines(s string) string {
	// Convert CRLF -> LF for normalization, then back doesn’t matter for NodeBB
	s = strings.ReplaceAll(s, "\r\n", "\n")
	// collapse 3+ newlines down to 2
	re := regexp.MustCompile(`\n{3,}`)
	s = re.ReplaceAllString(s, "\n\n")
	return s
}
