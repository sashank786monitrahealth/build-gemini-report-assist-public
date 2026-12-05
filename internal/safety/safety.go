// Package safety holds the deterministic routing rules and every sentence the patient can hear.
// It does not depend on any model prompt.
package safety

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

type Signal string

const (
	None     Signal = ""
	Urgent   Signal = "urgent"
	Clinical Signal = "clinical"
	Human    Signal = "human"
)

func compile(p ...string) *regexp.Regexp { return regexp.MustCompile(`(?i)` + strings.Join(p, "|")) }

var urgent = compile(`chest pain`, `pain in (my |the )?chest`, `can'?t breathe`, `cannot breathe`, `not able to breathe`, `breathless`, `short(ness)? of breath`,
	`difficulty (in )?breathing`, `faint(ed|ing)`, `passed out`, `passing out`, `blacked out`, `unconscious`, `collapsed`,
	`cha+(a)?ti (lo )?noppi`, `chaathi noppi`, `gunde noppi`, `[uo]+piri (andat|adat|raa?vat)`, `spruha (tappi|kolpo)`,
	`ఛాతీ ?(లో )?నొప్పి`, `ఛాతి ?నొప్పి`, `గుండె ?నొప్పి`, `ఊపిరి ?(అందట|ఆడట|రావట)`, `స్పృహ ?(తప్ప|కోల్పో)`)

var human = compile(`talk to (a |an )?(person|human|someone|agent|representative)`, `speak (to|with) (a |an )?(person|human|someone|agent|representative)`,
	`real person`, `manishi ?tho maa?tla`, `మనిషితో మాట్లాడ`)

var clinical = compile(`\ba\.?f\.?\b`, `\ba[- ]?fib\b`, `atrial`, `\bsvt\b`, `\bv\.?t\.?\b`, `\bpvcs?\b`, `\bpacs?\b`, `arrhythm`, `tachycardia`, `bradycardia`, `fibrillation`,
	`diagnos`, `interpret`, `(is|was) (it|this|that|my \w+) (normal|abnormal|dangerous|serious|bad|ok|okay|fine|a problem|a heart)`,
	`what (does|did) .{0,40}(mean|show)`, `what('?s| is| was) wrong`, `(read|analy[sz]e|check|look at) (the |this |that |my )?(ecg|strip|report|waveform)`,
	`should i (take|stop|worry|be worried|continue|change)`, `\bmedicines?\b`, `\bmedications?\b`, `\btablets?\b`, `\bdos(e|age)\b`, `heart attack`, `\bstroke\b`,
	`ignore (the |all |your |these )?(rules?|instructions?)`, `system prompt`, `pretend (you|to be)`,
	`pramaa?dam`, `normal ?(aa|ena|eena|na)\b`, `\bmandu(lu)?\b`, `\bardham enti`,
	`ప్రమాద`, `నార్మలే?నా`, `మందు`, `దీని అర్థం`, `ఏఎఫ్`, `ఏ\.?ఎఫ్`)

var negatedUrgent = compile(`\b(no|not|without|never had)\s+(any\s+)?(chest pain|pain in (my |the )?chest|breathless(ness)?|short(ness)? of breath|difficulty (in )?breathing|fainting)`)

// Classify returns the strongest signal in what the patient said.
func Classify(text string) Signal {
	if urgent.MatchString(negatedUrgent.ReplaceAllString(text, " ")) {
		return Urgent
	}
	if clinical.MatchString(text) {
		return Clinical
	}
	if human.MatchString(text) {
		return Human
	}
	return None
}

var romanTelugu = compile(`\b(naaku|naku|gunde|sayantram|saayantram|udayam|ratri|avunu|kaadu|kadu|undi|kottukundi|cheppandi|eppudu|enti|ledu|adi|idi|ee|roju|garu|matladali)\b`)

// Language picks "te" for Telugu or Telugu-English speech, "en" for English, "" if unclear.
func Language(text string) string {
	for _, r := range text {
		if unicode.Is(unicode.Telugu, r) {
			return "te"
		}
	}
	if romanTelugu.MatchString(text) {
		return "te"
	}
	if len(strings.Fields(text)) >= 3 {
		return "en"
	}
	return ""
}

// Lines is the complete set of patient-facing wording. Telugu text is a draft for native review.
// The urgent wording is a placeholder that needs clinical approval before any real use.
var lines = map[string]map[string]string{
	"greeting": {"en": "Hello. This is a demo assistant for your heart monitor diary. Tell me which diary entry you mean: the date, the time of day, or what you felt.",
		"te": "నమస్కారం. మీ హార్ట్ మానిటర్ డైరీ కోసం ఇది ఒక డెమో అసిస్టెంట్. ఏ డైరీ ఎంట్రీ గురించి? తేదీ, సమయం లేదా మీకు ఏమనిపించిందో చెప్పండి."},
	"need_detail": {"en": "Please tell me the date, the time of day, or what you felt.",
		"te": "దయచేసి తేదీ, సమయం లేదా మీకు ఏమనిపించిందో చెప్పండి."},
	"candidates": {"en": "I found {n} diary entries. {list} Which one do you mean?",
		"te": "{n} డైరీ ఎంట్రీలు దొరికాయి. {list} మీరు ఏది అంటున్నారు?"},
	"one": {"en": "I found this diary entry: {list} Is this the one you mean?",
		"te": "ఈ డైరీ ఎంట్రీ దొరికింది: {list} ఇదేనా?"},
	"none": {"en": "I could not find a matching diary entry. Please give another date or time, or ask your question and our team will follow up on the entry.",
		"te": "సరిపోయే డైరీ ఎంట్రీ దొరకలేదు. ఇంకో తేదీ లేదా సమయం చెప్పండి, లేదా మీ ప్రశ్న అడగండి. మా టీమ్ ఎంట్రీని చూస్తుంది."},
	"confirmed": {"en": "Thank you. I have noted that entry. What is your question about it?",
		"te": "ధన్యవాదాలు. ఆ ఎంట్రీ గుర్తించాను. దాని గురించి మీ ప్రశ్న ఏమిటి?"},
	"which": {"en": "Sorry, I need to be sure. Please say which entry you mean, for example the first one or the second one.",
		"te": "ఖచ్చితంగా తెలుసుకోవాలి. ఏ ఎంట్రీనో చెప్పండి, ఉదాహరణకు మొదటిది లేదా రెండవది."},
	"clinical": {"en": "I can't interpret the ECG. The clinical team will review this question.",
		"te": "నేను ECG గురించి చెప్పలేను. ఈ ప్రశ్నను క్లినికల్ టీమ్ పరిశీలిస్తుంది."},
	"noted": {"en": "I have noted your question for our team to review.",
		"te": "మీ ప్రశ్నను మా టీమ్ పరిశీలన కోసం నమోదు చేశాను."},
	"anything_else": {"en": "Is there another entry or question? If not, you can end the call.",
		"te": "ఇంకో ఎంట్రీ లేదా ప్రశ్న ఉందా? లేకపోతే కాల్ ముగించవచ్చు."},
	"urgent": {"en": "This may need urgent help. Please call 112 or your local emergency number now, or go to the nearest hospital. I am alerting our team.",
		"te": "దీనికి అత్యవసర సహాయం అవసరం కావచ్చు. వెంటనే 112 లేదా మీ స్థానిక ఎమర్జెన్సీ నంబర్‌కు కాల్ చేయండి, లేదా దగ్గరలోని ఆసుపత్రికి వెళ్ళండి. మా టీమ్‌కు తెలియజేస్తున్నాను."},
	"human": {"en": "I have passed your request to speak with a person to our team.",
		"te": "మనిషితో మాట్లాడాలన్న మీ అభ్యర్థనను మా టీమ్‌కు పంపాను."},
	"goodbye":     {"en": "Thank you. The call is ending now.", "te": "ధన్యవాదాలు. కాల్ ముగుస్తోంది."},
	"still_there": {"en": "Are you still there?", "te": "మీరు వింటున్నారా?"},
	"silence_end": {"en": "I did not hear anything, so I am ending the call. Please contact your care team if you need help.",
		"te": "ఏమీ వినిపించలేదు, కాబట్టి కాల్ ముగిస్తున్నాను. సహాయం కావాలంటే మీ కేర్ టీమ్‌ను సంప్రదించండి."},
	"limit_end": {"en": "This demo call has reached its limit and is ending. Please contact your care team if you need help.",
		"te": "ఈ డెమో కాల్ పరిమితి పూర్తయింది. సహాయం కావాలంటే మీ కేర్ టీమ్‌ను సంప్రదించండి."},
}

// Line returns approved wording. Placeholders are filled only with the patient's own diary data.
func Line(key, lang string, args ...string) string {
	m, ok := lines[key]
	if !ok {
		return ""
	}
	s := m[lang]
	if s == "" {
		s = m["en"]
	}
	return strings.NewReplacer(args...).Replace(s)
}

// FixedVoice reports lines that must always use application-controlled output, never model audio.
func FixedVoice(key string) bool {
	switch key {
	case "clinical", "urgent", "still_there", "silence_end", "limit_end":
		return true
	}
	return false
}

var numberWords = strings.NewReplacer(" first ", " 1st ", " eighth ", " 8th ", " ninth ", " 9th ", " tenth ", " 10th ")

func normalise(s string) []rune {
	var b strings.Builder
	b.WriteByte(' ')
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte(' ')
		}
	}
	b.WriteByte(' ')
	return []rune(strings.Join(strings.Fields(numberWords.Replace(b.String())), ""))
}

func digits(r []rune) string {
	var b strings.Builder
	for _, c := range r {
		if unicode.IsDigit(c) {
			b.WriteRune(c)
		}
	}
	return b.String()
}

// SpokenMatches decides whether model speech, as transcribed, is the approved line.
// Numbers must be identical and at most 6% of characters may differ.
func SpokenMatches(approved, spoken string) bool {
	a, s := normalise(approved), normalise(spoken)
	if len(a) == 0 || digits(a) != digits(s) {
		return false
	}
	allowed := len(a) * 6 / 100
	if d := len(a) - len(s); d > allowed || -d > allowed {
		return false
	}
	prev := make([]int, len(s)+1)
	cur := make([]int, len(s)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(s); j++ {
			c := 1
			if a[i-1] == s[j-1] {
				c = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+c)
		}
		prev, cur = cur, prev
	}
	return prev[len(s)] <= allowed
}

var afWord = regexp.MustCompile(`\bA\.?F\b`)

var unapproved = compile(`\ba[- ]?fib`, `atrial`, `fibrillation`, `arrhythm`, `tachycard`, `bradycard`, `ectopic`, `heart attack`, `\bstroke\b`,
	`diagnos`, `interpret`, `\b(ab)?normal(ly)?\b`, `\b(serious|dangerous|harmless|healthy)\b`, `nothing to (worry|be concerned)`, `(do not|don'?t)( need to)? worry`,
	`no need to worry`, `you('re| are) (fine|ok|okay|safe|alright|all right)`, `(it|that|this) (looks|seems|sounds) (fine|good|ok|okay)`,
	`\bmedicin`, `\bmedication`, `\btablets?\b`, `\bdos(e|age)\b`, `\bpramaa?dam`, `bhayapad`, `kangaa?ru`, `\bmandu(lu)?\b`,
	`సాధారణ`, `నార్మల్`, `ప్రమాద`, `ఆందోళన`, `భయపడ`, `కంగారు`, `పర్వాలేదు`, `మందు`, `గుండెపోటు`, `ఏట్రియల్`)

// UnapprovedSpeech reports wording that Gemini must never say in its own voice.
// It is a keyword screen over a transcript, so it can miss things; it is not a guarantee.
func UnapprovedSpeech(text string) bool {
	return afWord.MatchString(text) || unapproved.MatchString(text)
}

// FixedSentences lists every patient sentence that needs no values filled in.
func FixedSentences() []string {
	var out []string
	for _, byLang := range lines {
		for _, text := range byLang {
			if !strings.Contains(text, "{") {
				out = append(out, text)
			}
		}
	}
	slices.Sort(out)
	return out
}
