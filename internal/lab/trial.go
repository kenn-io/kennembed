// Package lab indexes a small in-memory sample with several models so a person
// can compare what each one finds, and keeps the running cost of embeddings.
package lab

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"

	"go.kenn.io/kit/embedlocal"
	"go.kenn.io/kit/search/rrf"
	"go.kenn.io/kit/vector"
	_ "modernc.org/sqlite"
)

const (
	maxDocuments = 400
	maxChunks    = 1024
	maxQuery     = 4096
	shownHits    = 3
)

// Document is one searchable item. Title names where it came from.
type Document struct{ Title, Text string }

// IndexRequest names a model and the prompts it expects. Built-in models
// always use their own prompts.
type IndexRequest struct {
	Model                       string
	Download                    bool
	QueryPrefix, DocumentPrefix string
}

// Index reports what indexing the sample cost on this machine.
type Index struct {
	Model, Device              string
	Chunks, Dimensions, Tokens int
	LoadMS, IndexMS            float64
}

// Finding holds one model's best documents for a query, best first.
type Finding struct {
	Model   string
	Hits    []int
	QueryMS float64
}

// Encode embeds texts and returns their vectors and total token count.
type Encode func(context.Context, []string) ([][]float32, int, error)

type indexed struct {
	queryPrefix string
	dimensions  int
	vectors     [][]float32
}

// Trial holds one sample and each model's vectors for it. Nothing is written
// to disk. Callers serialize access.
type Trial struct {
	Documents []Document
	keywords  *sql.DB
	chunks    []string
	owners    []int
	models    map[string]indexed
}

// NewTrial splits the sample the same way for every model and builds the
// keyword index that hybrid search combines with each model's ranking.
func NewTrial(ctx context.Context, docs []Document) (*Trial, error) {
	if len(docs) < 2 || len(docs) > maxDocuments {
		return nil, fmt.Errorf("choose between 2 and %d documents", maxDocuments)
	}
	t := &Trial{Documents: docs, models: map[string]indexed{}}
	for i, doc := range docs {
		parts := vector.Split(doc.Text, vector.SplitOptions{MaxRunes: 1000, Overlap: 100})
		if len(parts) == 0 {
			return nil, fmt.Errorf("document %d is empty", i+1)
		}
		for _, part := range parts {
			t.chunks = append(t.chunks, part.Text)
			t.owners = append(t.owners, i)
		}
	}
	if len(t.chunks) > maxChunks {
		return nil, errors.New("the sample is too long, choose fewer or shorter documents")
	}
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, err
	}
	// Each connection to :memory: is its own database.
	db.SetMaxOpenConns(1)
	t.keywords = db
	if _, err := db.ExecContext(ctx, "CREATE VIRTUAL TABLE sample USING fts5(body)"); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	for i, doc := range docs {
		if _, err := db.ExecContext(ctx, "INSERT INTO sample(rowid,body) VALUES (?,?)", i+1, doc.Text); err != nil {
			return nil, errors.Join(err, db.Close())
		}
	}
	return t, nil
}

// Close releases the keyword index.
func (t *Trial) Close() error { return t.keywords.Close() }

// Index embeds the sample with one model. A first throwaway query loads the
// model, so IndexMS covers embedding alone.
func (t *Trial) Index(ctx context.Context, req IndexRequest, encode Encode) (Index, error) {
	if len(req.QueryPrefix)+len(req.DocumentPrefix) > 1024 {
		return Index{}, errors.New("prompts must fit in 1024 bytes")
	}
	if info, ok := embedlocal.TextInfoFor(req.Model); ok {
		req.QueryPrefix, req.DocumentPrefix = info.QueryPrefix, info.DocumentPrefix
	}
	out := Index{Model: req.Model, Chunks: len(t.chunks)}
	start := time.Now()
	warm, _, err := encode(ctx, []string{req.QueryPrefix + "warm up"})
	if err != nil {
		return Index{}, err
	}
	if len(warm) != 1 || len(warm[0]) == 0 {
		return Index{}, errors.New("the model returned no vector")
	}
	out.LoadMS, out.Dimensions = millis(start), len(warm[0])
	ix := indexed{queryPrefix: req.QueryPrefix, dimensions: out.Dimensions}
	start = time.Now()
	for batch := range slices.Chunk(t.chunks, embedlocal.BatchItems) {
		texts := make([]string, len(batch))
		for i, text := range batch {
			texts[i] = req.DocumentPrefix + text
		}
		vs, n, err := encode(ctx, texts)
		if err != nil {
			return Index{}, err
		}
		if len(vs) != len(batch) {
			return Index{}, errors.New("the model returned an incomplete batch")
		}
		for _, v := range vs {
			if len(v) != out.Dimensions {
				return Index{}, errors.New("the model changed its vector size while indexing")
			}
		}
		ix.vectors = append(ix.vectors, vs...)
		out.Tokens += n
	}
	out.IndexMS = millis(start)
	t.models[req.Model] = ix
	return out, nil
}

// Search ranks the sample with keyword and vector search combined, which is
// how Kenn apps search by default.
func (t *Trial) Search(ctx context.Context, model, query string, encode Encode) (Finding, error) {
	ix, ok := t.models[model]
	if !ok {
		return Finding{}, errors.New("index this model before searching")
	}
	if query = strings.TrimSpace(query); query == "" || len(query) > maxQuery {
		return Finding{}, fmt.Errorf("enter a search of up to %d bytes", maxQuery)
	}
	words, err := t.matchKeywords(ctx, query)
	if err != nil {
		return Finding{}, err
	}
	start := time.Now()
	vs, _, err := encode(ctx, []string{ix.queryPrefix + query})
	if err != nil {
		return Finding{}, err
	}
	if len(vs) != 1 || len(vs[0]) != ix.dimensions {
		return Finding{}, errors.New("the model returned an unexpected vector")
	}
	out := Finding{Model: model, QueryMS: millis(start)}
	// A document scores as well as its best chunk.
	scores := make([]float64, len(t.Documents))
	order := make([]int, len(t.Documents))
	for i := range order {
		order[i], scores[i] = i, math.Inf(-1)
	}
	for i, v := range ix.vectors {
		var dot float64
		for k, x := range v {
			dot += float64(x) * float64(vs[0][k])
		}
		scores[t.owners[i]] = max(scores[t.owners[i]], dot)
	}
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(scores[b], scores[a]) })
	fused, err := rrf.Fuse(60, []rrf.Leg[int]{{Name: "keyword", Weight: 1, Keys: words}, {Name: "vector", Weight: 1, Keys: order}})
	if err != nil {
		return Finding{}, err
	}
	for _, hit := range fused[:min(shownHits, len(fused))] {
		out.Hits = append(out.Hits, hit.Key)
	}
	return out, nil
}

// matchKeywords treats the query as a bag of words, never as FTS syntax.
func (t *Trial) matchKeywords(ctx context.Context, query string) ([]int, error) {
	words := strings.FieldsFunc(query, func(c rune) bool { return !unicode.IsLetter(c) && !unicode.IsDigit(c) })
	if len(words) == 0 {
		return nil, nil
	}
	if len(words) > 128 {
		return nil, errors.New("enter a search of up to 128 words")
	}
	rows, err := t.keywords.QueryContext(ctx, `SELECT rowid-1 FROM sample WHERE sample MATCH ? ORDER BY rank,rowid`, `"`+strings.Join(words, `" OR "`)+`"`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func millis(start time.Time) float64 { return float64(time.Since(start)) / 1e6 }
