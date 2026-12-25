package catalog

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// songName is what the name cell of a song says. The first line is the title, often as
// "Other Artist - Title". Credits follow in brackets, such as "(feat. X & Y)".
type songName struct {
	title string   // "" when unknown
	leads []string // empty means the main artist, unless leadUnknown
	// leadUnknown is true if the sheet says that the lead artist isn't known.
	leadUnknown bool
	features    []string
	producers   []string
	engineers   []string
	altTitles   []string
	markers     []string
}

// maxCreditLength is how much of a name or credit is read, in bytes. Real ones are far
// shorter, and splitting takes longer than linear time.
const maxCreditLength = 4000

func clip(s string) string {
	if len(s) <= maxCreditLength {
		return s
	}
	return strings.ToValidUTF8(s[:maxCreditLength], "")
}

// parseSongName reads a song's name cell. artistCell is the text of the sheet's artist
// column: it wins if it says anything, even if that is "???".
func parseSongName(cellText, artistCell string) songName {
	cellText = clip(cellText)
	name := songName{leads: splitNames(artistCell)}
	artistListed := len(name.leads) > 0
	firstLine := true
	var title strings.Builder
	for _, part := range splitGroups(cellText) {
		if part.bracket == 0 {
			first, _, more := strings.Cut(part.text, "\n")
			if firstLine {
				title.WriteString(first)
			}
			// Loose text on a later line is neither a title nor a credit, so it is dropped.
			firstLine = firstLine && !more
			continue
		}
		role, names := parseCredit(part)
		switch {
		case role == roleFeature:
			name.features = appendNames(name.features, names)
		case role == roleProducer:
			name.producers = appendNames(name.producers, names)
		case role == roleEngineer:
			name.engineers = appendNames(name.engineers, names)
		case role == roleOther:
			// Reference tracks and the like: not a performer of this version.
		case firstLine:
			title.WriteString(part.raw)
		case part.bracket == '[':
			name.markers = append(name.markers, part.text)
		default:
			name.altTitles = appendNames(name.altTitles, splitAltNames(part.text))
		}
	}

	text, emoji := cutMarkers(title.String())
	name.markers = appendNames(appendNames(nil, emoji), name.markers)
	// "Runaway - Live" is a title, so with an artist in the column only that artist, or an
	// unknown one, is cut off the title.
	if lead, rest, ok := cutLead(text); ok {
		leads := splitNames(lead)
		if !artistListed {
			name.leads, text = leads, rest
			name.leadUnknown = len(leads) == 0
		} else if len(appendNames(slices.Clone(name.leads), leads)) == len(name.leads) {
			text = rest
		}
	}
	name.leadUnknown = name.leadUnknown || artistCell != "" && len(name.leads) == 0
	name.title = cleanTitle(text)
	return name
}

type group struct {
	bracket rune   // '(' or '[', or 0 for text outside brackets
	text    string // without the outer brackets
	raw     string
}

// splitGroups splits text into its outermost bracket groups and what is between them. A
// bracket that is never closed ends with its line.
func splitGroups(text string) []group {
	var groups []group
	runes := []rune(text)
	start := 0
	flush := func(end int) {
		if start < end {
			s := string(runes[start:end])
			groups = append(groups, group{text: s, raw: s})
		}
	}
	for i := 0; i < len(runes); i++ {
		if runes[i] != '(' && runes[i] != '[' {
			continue
		}
		flush(i)
		end, after := groupEnd(runes, i)
		groups = append(groups, group{
			bracket: runes[i],
			text:    strings.TrimSpace(string(runes[i+1 : end])),
			raw:     string(runes[i:after]),
		})
		start = after
		i = after - 1
	}
	flush(len(runes))
	return groups
}

// groupEnd returns where the content of the group opened at i ends, and where the text
// after the group starts.
func groupEnd(runes []rune, i int) (end, after int) {
	open, closing := runes[i], ')'
	if open == '[' {
		closing = ']'
	}
	depth := 0
	for j := i; j < len(runes); j++ {
		switch runes[j] {
		case open:
			depth++
		case closing:
			if depth--; depth == 0 {
				return j, j + 1
			}
		}
	}
	line := i
	for line < len(runes) && runes[line] != '\n' {
		line++
	}
	end = line
	for end > i+1 && strings.ContainsRune(")] ", runes[end-1]) {
		end--
	}
	return end, line
}

type role int

const (
	roleNone role = iota
	roleFeature
	roleProducer
	roleEngineer
	roleExecProducer
	roleOther
)

// creditPatterns need a dot or a longer word where the short form could start a title.
var creditPatterns = []struct {
	role    role
	pattern *regexp.Regexp
}{
	{roleExecProducer, regexp.MustCompile(`^(?i:exec(?:utive)?\.?\s*prod(?:\.|uced|ucers?|uction)?(?:\s+by)?)[\s:.]+`)},
	{roleProducer, regexp.MustCompile(`^(?i:(?:co-?|add(?:itional)?\.?\s*)?prod(?:\.|uced|ucers?|uction)?(?:\s+by)?)[\s:.]+`)},
	{roleFeature, regexp.MustCompile(`^(?i:feat\.?|ft\.?|featuring|add\.|w/)[\s:]*`)},
	// "(With You)" is a title, so only the lowercase form is a credit.
	{roleFeature, regexp.MustCompile(`^(?:with\.?|(?i:collab(?:oration)? with|with:))\s+`)},
	{roleEngineer, regexp.MustCompile(`^(?i:eng(?:ineer(?:ed)?)?\.|engineered by)[\s:]*`)},
	{roleOther, regexp.MustCompile(`^(?i:ref\.|mix(?:ed)?\.|mixed by|mastered by|hosted by|rec\.|dir\.|photo\.)[\s:]*`)},
}

func parseCredit(g group) (role, []string) {
	if g.bracket != '(' && g.bracket != '[' {
		return roleNone, nil
	}
	for _, c := range creditPatterns {
		if loc := c.pattern.FindStringIndex(g.text); loc != nil && loc[1] < len(g.text) {
			return c.role, splitNames(g.text[loc[1]:])
		}
	}
	return roleNone, nil
}

var nameSeparator = regexp.MustCompile(`\s*(?:,|;|\n)\s*&?\s*|\s+&\s+`)

// splitNames splits "A, B & C". It leaves out unknown names, so the result is empty when
// the sheet doesn't really name anyone.
func splitNames(s string) []string {
	var names []string
	for _, name := range splitOutsideQuotes(clip(s)) {
		name = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(name), "(?)"))
		// The one comma that is known to belong to a name.
		if strings.EqualFold(name, "The Creator") && len(names) > 0 && strings.EqualFold(names[len(names)-1], "Tyler") {
			names[len(names)-1] += ", " + name
			continue
		}
		if !isUnknown(name) {
			names = appendNames(names, []string{name})
		}
	}
	return names
}

// splitOutsideQuotes splits at separators, but keeps a quoted name such as "X & Y" whole.
func splitOutsideQuotes(s string) []string {
	var parts []string
	start := 0
	for _, loc := range nameSeparator.FindAllStringIndex(s, -1) {
		if strings.Count(s[:loc[0]], `"`)%2 == 1 && strings.Contains(s[loc[1]:], `"`) {
			continue
		}
		parts = append(parts, s[start:loc[0]])
		start = loc[1]
	}
	return append(parts, s[start:])
}

func appendNames(names, more []string) []string {
	for _, name := range more {
		if !slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, name) }) {
			names = append(names, name)
		}
	}
	return names
}

var unknownValue = regexp.MustCompile(`^(?i:[\s?*.\-–—]*|n/?a|unknown|tbd|tba|none|link needed)$`)

// isUnknown reports whether a value only says that the sheet doesn't know it.
func isUnknown(s string) bool { return unknownValue.MatchString(s) }

var leadSeparator = regexp.MustCompile(`\s+[-–—]\s+`)

// cutLead splits "Artist - Title". The separator inside brackets belongs to the title.
func cutLead(text string) (lead, title string, ok bool) {
	loc := leadSeparator.FindStringIndex(text)
	if loc == nil {
		return "", text, false
	}
	lead, title = text[:loc[0]], text[loc[1]:]
	if lead == "" || title == "" || strings.Count(lead, "(") != strings.Count(lead, ")") ||
		strings.Count(lead, "[") != strings.Count(lead, "]") {
		return "", text, false
	}
	return lead, title, true
}

var versionTag = regexp.MustCompile(`\[[^\]]*\]`)

// cleanTitle drops the asterisk that marks an unofficial title, and returns "" if the
// title isn't known.
func cleanTitle(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	s = strings.TrimSpace(strings.TrimRight(s, "* "))
	s = strings.ReplaceAll(s, "* [", " [")
	s = strings.ReplaceAll(s, "* (", " (")
	if isUnknown(versionTag.ReplaceAllString(s, "")) && !isPlaceholder(s) {
		return ""
	}
	return s
}

// isPlaceholder reports whether the title is a label for several unnamed songs, such as
// "[Unknown X Collaborations]".
func isPlaceholder(s string) bool {
	return strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") && strings.Contains(s, " ")
}

// cutMarkers takes the emoji off the front of a title, where sheets rank songs. Emoji that
// come later belong to the title.
func cutMarkers(s string) (rest string, emoji []string) {
	rest = strings.TrimSpace(s)
	for {
		runes := []rune(rest)
		n := 0
		for n < len(runes) && isEmoji(runes[n]) {
			n++
		}
		if n == 0 || strings.TrimSpace(string(runes[n:])) == "" {
			return rest, emoji
		}
		// Variation selectors and joiners make one emoji out of several runes.
		start := 0
		for i := 1; i <= n; i++ {
			if i == n || !isEmojiJoint(runes[i]) && !isEmojiJoint(runes[i-1]) || runes[i-1] == 0xFE0F && !isEmojiJoint(runes[i]) {
				emoji = append(emoji, string(runes[start:i]))
				start = i
			}
		}
		rest = strings.TrimSpace(string(runes[n:]))
	}
}

func isEmojiJoint(r rune) bool { return r == 0x200D || r == 0xFE0F || r >= 0x1F3FB && r <= 0x1F3FF }

func isEmoji(r rune) bool {
	return isEmojiJoint(r) || r >= 0x1F000 && r <= 0x1FAFF || r >= 0x2600 && r <= 0x27BF ||
		r >= 0x2B00 && r <= 0x2BFF || r >= 0x2300 && r <= 0x23FF
}

// nameKey reduces a name to what stays the same when a sheet spells it slightly
// differently: lowercase letters and digits, without accents.
func nameKey(name string) string {
	var key strings.Builder
	for _, r := range norm.NFKD.String(strings.ToLower(name)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			key.WriteRune(r)
		}
	}
	if key.Len() == 0 {
		return strings.TrimSpace(strings.ToLower(name)) // a name like "???" or "💔"
	}
	return key.String()
}
