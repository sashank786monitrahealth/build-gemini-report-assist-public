// Package evidence reads diary entries and resolves strip and report references.
// Strips and reports are only ever served to the authorised staff viewer.
// Nothing in this package sends their contents to a model.
package evidence

import (
	"bytes"
	"context"
	"embed"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"cloud.google.com/go/storage"
)

//go:embed all:fixtures
var fixtureFS embed.FS

var IST = time.FixedZone("IST", 5*3600+30*60)

var ErrNotFound = errors.New("evidence not found")

type Reader interface {
	Read(ctx context.Context, key string) ([]byte, error)
}

type fixtureReader struct{}

func (fixtureReader) Read(_ context.Context, key string) ([]byte, error) {
	b, err := fixtureFS.ReadFile("fixtures/" + key)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	return b, err
}

type gcsReader struct{ b *storage.BucketHandle }

func (g gcsReader) Read(ctx context.Context, key string) ([]byte, error) {
	r, err := g.b.Object(key).NewReader(ctx)
	if errors.Is(err, storage.ErrObjectNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(io.LimitReader(r, 32<<20))
}

type Session struct {
	RentalID   string `json:"rentalId"`
	TemplateID string `json:"templateId"`
	Label      string `json:"label"`
}

type Entry struct {
	RentalID   string   `json:"rentalId"`
	TemplateID string   `json:"templateId"`
	EpisodeID  string   `json:"episodeId"`
	Row        string   `json:"row"`
	Words      string   `json:"words"` // original diary wording
	Language   string   `json:"language"`
	LocalTime  string   `json:"localTime"`
	HasStrip   bool     `json:"hasStrip"`
	Concepts   []string `json:"concepts"`

	At time.Time `json:"at"`
}

type Repo struct {
	r                Reader
	prefix, indexKey string
	Glossary         Glossary

	mu    sync.Mutex
	cache map[string][]Entry
}

func New(r Reader, prefix, indexKey string) (*Repo, error) {
	g, err := loadGlossary()
	if err != nil {
		return nil, err
	}
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	return &Repo{r: r, prefix: prefix, indexKey: indexKey, Glossary: g, cache: map[string][]Entry{}}, nil
}

func NewFixtures() (*Repo, error) {
	return New(fixtureReader{}, "monitoring-sessions/", "monitoring-sessions/monitoring-sessions.csv")
}

func NewGCS(ctx context.Context, bucket, prefix, indexKey string) (*Repo, error) {
	c, err := storage.NewClient(ctx)
	if err != nil {
		return nil, err
	}
	return New(gcsReader{c.Bucket(bucket)}, prefix, indexKey)
}

var safeID = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

func table(b []byte) ([]map[string]string, error) {
	rows, err := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF}))).ReadAll()
	if err != nil || len(rows) == 0 {
		return nil, fmt.Errorf("invalid csv: %v", err)
	}
	var out []map[string]string
	for _, row := range rows[1:] {
		m := map[string]string{}
		for i, h := range rows[0] {
			m[strings.TrimSpace(h)] = row[i]
		}
		out = append(out, m)
	}
	return out, nil
}

// Sessions lists the sessions in the index. Names, ages and genders are not returned.
func (p *Repo) Sessions(ctx context.Context) ([]Session, error) {
	b, err := p.r.Read(ctx, p.indexKey)
	if err != nil {
		return nil, fmt.Errorf("read session index: %w", err)
	}
	rows, err := table(b)
	if err != nil {
		return nil, err
	}
	var out []Session
	for _, m := range rows {
		s := Session{RentalID: strings.TrimSpace(m["rental_id"]), TemplateID: strings.TrimSpace(m["template_id"])}
		if safeID.MatchString(s.RentalID) && safeID.MatchString(s.TemplateID) {
			s.Label = "Session " + s.RentalID
			out = append(out, s)
		}
	}
	return out, nil
}

func (p *Repo) session(ctx context.Context, rental, template string) (Session, error) {
	all, err := p.Sessions(ctx)
	if err != nil {
		return Session{}, err
	}
	for _, s := range all {
		if s.RentalID == rental && s.TemplateID == template {
			return s, nil
		}
	}
	return Session{}, ErrNotFound
}

func (p *Repo) base(rental string) string { return p.prefix + "rent_" + rental + "/" }

func (p *Repo) stripKey(rental, template, episode string) string {
	return p.base(rental) + "metadata/strip_" + template + "-" + episode + ".png"
}

// Entries returns the diary entries of one session, oldest first.
func (p *Repo) Entries(ctx context.Context, rental, template string) ([]Entry, error) {
	if _, err := p.session(ctx, rental, template); err != nil {
		return nil, err
	}
	key := rental + "/" + template
	p.mu.Lock()
	defer p.mu.Unlock()
	if e, ok := p.cache[key]; ok {
		return e, nil
	}
	b, err := p.r.Read(ctx, p.base(rental)+"metadata/diary_"+rental+"_"+template+".csv")
	if err != nil {
		return nil, fmt.Errorf("read diary: %w", err)
	}
	rows, err := table(b)
	if err != nil {
		return nil, err
	}
	out := []Entry{}
	for _, m := range rows {
		if !strings.EqualFold(strings.TrimSpace(m["symptomInputType"]), "Diary") {
			continue
		}
		id := strings.TrimSpace(m["symptom_id"]) // kept as an exact string
		us, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			continue
		}
		at := time.UnixMicro(us).In(IST)
		e := Entry{RentalID: rental, TemplateID: template, EpisodeID: id, Row: m["RowNumber"], Words: m["SymptomList"],
			Language: m["LanguageCode"], At: at, LocalTime: at.Format("Mon 2 Jan 2006, 3:04:05 PM") + " IST"}
		e.Concepts = p.Glossary.Concepts(e.Words)
		_, err = p.r.Read(ctx, p.stripKey(rental, template, id))
		if err != nil && !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		e.HasStrip = err == nil
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	p.cache[key] = out
	return out, nil
}

// Entry returns one entry only if it belongs to the given session.
func (p *Repo) Entry(ctx context.Context, rental, template, episode string) (Entry, error) {
	all, err := p.Entries(ctx, rental, template)
	if err != nil {
		return Entry{}, err
	}
	for _, e := range all {
		if e.EpisodeID == episode {
			return e, nil
		}
	}
	return Entry{}, ErrNotFound
}

// Strip and Report validate ownership before building any object key.
func (p *Repo) Strip(ctx context.Context, rental, template, episode string) ([]byte, error) {
	e, err := p.Entry(ctx, rental, template, episode)
	if err != nil {
		return nil, err
	}
	return p.r.Read(ctx, p.stripKey(e.RentalID, e.TemplateID, e.EpisodeID))
}

func (p *Repo) Report(ctx context.Context, rental, template string) ([]byte, error) {
	s, err := p.session(ctx, rental, template)
	if err != nil {
		return nil, err
	}
	return p.r.Read(ctx, p.base(s.RentalID)+"reports/report-"+s.RentalID+"-"+s.TemplateID+".pdf")
}
