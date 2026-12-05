package evidence

import (
	_ "embed"
	"encoding/json"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

//go:embed glossary.json
var glossaryJSON []byte

type Glossary struct {
	Version       string              `json:"version"`
	Status        string              `json:"status"`
	Symptoms      map[string][]string `json:"symptoms"`
	DayParts      map[string][]string `json:"day_parts"`
	Abbreviations map[string]string   `json:"abbreviations"`
}

func loadGlossary() (Glossary, error) {
	var g Glossary
	err := json.Unmarshal(glossaryJSON, &g)
	return g, err
}

func match(table map[string][]string, text string) []string {
	text = strings.ToLower(text)
	var out []string
	for concept, words := range table {
		for _, w := range words {
			if strings.Contains(text, strings.ToLower(w)) {
				out = append(out, concept)
				break
			}
		}
	}
	sort.Strings(out)
	return out
}

// Concepts normalises symptom wording. It never maps wording to a rhythm or diagnosis.
func (g Glossary) Concepts(text string) []string { return match(g.Symptoms, text) }

// Query is what the patient has said about the entry they mean.
type Query struct {
	Day      int      `json:"day,omitempty"`
	Month    int      `json:"month,omitempty"`
	DayPart  string   `json:"dayPart,omitempty"`
	Hour     int      `json:"hour,omitempty"` // 24h, only when HasTime
	Minute   int      `json:"minute,omitempty"`
	HasTime  bool     `json:"hasTime,omitempty"`
	Concepts []string `json:"concepts,omitempty"`
}

func (q Query) Empty() bool {
	return q.Day == 0 && q.Month == 0 && q.DayPart == "" && !q.HasTime && len(q.Concepts) == 0
}

// Merge applies a correction on top of earlier details. Newer details win.
func (q Query) Merge(n Query) Query {
	if n.Day != 0 {
		q.Day = n.Day
	}
	if n.Month != 0 {
		q.Month = n.Month
	}
	if n.DayPart != "" {
		q.DayPart, q.HasTime = n.DayPart, false
	}
	if n.HasTime {
		q.Hour, q.Minute, q.HasTime, q.DayPart = n.Hour, n.Minute, true, ""
	}
	if len(n.Concepts) > 0 {
		q.Concepts = n.Concepts
	}
	return q
}

var months = map[string]int{"january": 1, "february": 2, "march": 3, "april": 4, "may": 5, "june": 6, "july": 7, "august": 8,
	"september": 9, "october": 10, "november": 11, "december": 12, "jun": 6, "జూన్": 6, "జనవరి": 1, "జులై": 7}

const monthAlt = `january|february|march|april|may|june|july|august|september|october|november|december|jun|జూన్|జనవరి|జులై`

var (
	reDayMonth = regexp.MustCompile(`(\d{1,2})(?:st|nd|rd|th)?\s*(?:of\s+)?(` + monthAlt + `)`)
	reMonthDay = regexp.MustCompile(`(` + monthAlt + `)\s*(\d{1,2})(?:st|nd|rd|th)?\b`)
	reDayOnly  = regexp.MustCompile(`\b(\d{1,2})(?:st|nd|rd|th)\b|(\d{1,2})\s*(?:tareekhu|tarikhu|తారీఖు|తేదీ)`)
	reClock    = regexp.MustCompile(`\b(\d{1,2})[:.](\d{2})\s*(a\.?m\.?|p\.?m\.?)?`)
	reHour     = regexp.MustCompile(`\b(\d{1,2})\s*(a\.?m\.?|p\.?m\.?|o'?clock|gantalaku|gantala|గంటల)`)
)

// Parse extracts date, time and symptom details from English, romanised Telugu or Telugu.
func (g Glossary) Parse(text string) Query {
	t := strings.ToLower(text)
	var q Query
	atoi := func(s string) int { n, _ := strconv.Atoi(s); return n }
	if m := reDayMonth.FindStringSubmatch(t); m != nil {
		q.Day, q.Month = atoi(m[1]), months[m[2]]
	} else if m := reMonthDay.FindStringSubmatch(t); m != nil {
		q.Month, q.Day = months[m[1]], atoi(m[2])
	} else if m := reDayOnly.FindStringSubmatch(t); m != nil {
		q.Day = atoi(m[1] + m[2])
	}
	if q.Day > 31 {
		q.Day = 0
	}
	if p := g.dayPart(t); p != "" {
		q.DayPart = p
	}
	h, min, suffix := -1, 0, ""
	if m := reClock.FindStringSubmatch(t); m != nil {
		h, min, suffix = atoi(m[1]), atoi(m[2]), m[3]
	} else if m := reHour.FindStringSubmatch(t); m != nil {
		h, suffix = atoi(m[1]), m[2]
	}
	if h >= 0 && h < 24 && min < 60 {
		pm := strings.HasPrefix(suffix, "p") || q.DayPart == "evening" || q.DayPart == "afternoon" || (q.DayPart == "night" && h >= 6)
		am := strings.HasPrefix(suffix, "a") || q.DayPart == "morning"
		if pm && h < 12 {
			h += 12
		}
		if am && h == 12 {
			h = 0
		}
		q.Hour, q.Minute, q.HasTime, q.DayPart = h, min, true, ""
	}
	q.Concepts = g.Concepts(t)
	return q
}

// dayPart returns the part of day mentioned last, so "not morning, evening" means evening.
func (g Glossary) dayPart(t string) string {
	best, at := "", -1
	for part, words := range g.DayParts {
		for _, w := range words {
			for from := 0; ; {
				i := strings.Index(t[from:], w)
				if i < 0 {
					break
				}
				i += from
				from = i + len(w)
				before := strings.TrimSpace(t[:i])
				after := strings.TrimSpace(t[from:])
				negated := strings.HasSuffix(before, "not") || strings.HasSuffix(before, "not the") || strings.HasPrefix(after, "kaadu") || strings.HasPrefix(after, "kadu") || strings.HasPrefix(after, "కాదు")
				if !negated && i > at {
					best, at = part, i
				}
			}
		}
	}
	return best
}

func inPart(t time.Time, part string) bool {
	h := t.Hour()
	switch part {
	case "morning":
		return h >= 4 && h < 12
	case "afternoon":
		return h >= 12 && h < 17
	case "evening":
		return h >= 17 && h < 22
	case "night":
		return h >= 20 || h < 4
	}
	return true
}

// Search returns every entry that fits all the details given. It never guesses a best match.
func Search(entries []Entry, q Query) []Entry {
	out := []Entry{}
	if q.Empty() {
		return out
	}
	for _, e := range entries {
		if (q.Day != 0 && e.At.Day() != q.Day) || (q.Month != 0 && int(e.At.Month()) != q.Month) || !inPart(e.At, q.DayPart) {
			continue
		}
		if q.HasTime {
			d := (e.At.Hour()*60 + e.At.Minute()) - (q.Hour*60 + q.Minute)
			if d < 0 {
				d = -d
			}
			if min(d, 1440-d) > 90 {
				continue
			}
		}
		if len(q.Concepts) > 0 && !slices.ContainsFunc(q.Concepts, func(c string) bool { return slices.Contains(e.Concepts, c) }) {
			continue
		}
		out = append(out, e)
	}
	return out
}
