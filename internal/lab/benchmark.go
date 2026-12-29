// Package lab compares retrieval methods on one bounded, in-memory sample.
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

// Each Kit guide question has one known target. This small offline exercise
// is distinct from the five published datasets.
var examples = []struct{ question, passage string }{
	{"Can I search without an internet connection?", "Completed model installations work offline. The local server can use cached Hugging Face weights or GGUF files on disk."},
	{"How do I reduce the space taken by my index?", "Request a shorter vector on both documents and queries. Reducing dimensions saves storage but can affect retrieval quality."},
	{"Can I bring weights from a different model manager?", "The ollama: selector reads GGUF blobs from Ollama's local store in place, without copying or modifying them."},
	{"Why is another application's indexing slowing down my searches?", "A shared server batches inputs across requests. Limit concurrent GPU batches and pending work to leave capacity for interactive queries."},
	{"Which accelerator does my Mac use?", "Apple silicon runs llama.cpp through Metal. Image models can use CoreML with CPU fallback."},
	{"How do I search photos with text?", "A paired text and vision model maps queries and JPEG previews into the same vector space."},
	{"Why are long paragraphs cut off?", "Tokenization uses the GGUF vocabulary and truncates at the context limit. Split documents into overlapping chunks to retain later sections."},
	{"Where can I change server settings?", "Command line flags override environment variables, which override the TOML configuration file in the user's home directory."},
	{"Can two models stay loaded together?", "The default resident model limit is one. Raise max_resident_models to avoid evictions when switching frequently."},
	{"How is a corrupted download detected?", "The installer checks pinned file sizes and SHA-256 digests before publishing a bundle."},
	{"How do I combine keyword matches and semantic relevance?", "Hybrid search uses reciprocal rank fusion to combine lexical and vector rankings without comparing raw scores."},
	{"Do I have to rebuild after changing models?", "Vectors from different models can be incompatible even at equal width. A changed vector space requires re-embedding the index."},
}

type ModelInfo struct {
	embedlocal.TextInfo
	Cached  bool
	Bytes   int64
	Problem string
}

type Request struct {
	Model                       string
	Documents                   []string
	Query                       string
	Relevant                    []int
	Download                    bool
	QueryPrefix, DocumentPrefix string
}

type Ranking struct {
	Hits []int
	NDCG *float64
}
type Comparison struct {
	Question                string
	Relevant                []int
	Keyword, Vector, Hybrid Ranking
}
type Result struct {
	CPUSeconds, GPUTimeMS      float64
	RSS                        uint64
	VRAM                       *uint64
	ModelBytes                 int64
	Model, Device              string
	Documents                  []string
	Comparisons                []Comparison
	Chunks, Dimensions, Tokens int
	LoadMS, IndexMS, QueryMS   float64
	VectorBytes                int64
}

type Encode func(context.Context, []string) ([][]float32, int, error)

// Trial holds the validated sample and its keyword results, ready to embed.
type Trial struct {
	model, queryPrefix string
	docs, chunks       []string
	owners             []int
	comparisons        []Comparison
}

// Prepare checks the entire sample before the caller downloads any weights.
func Prepare(ctx context.Context, req Request) (*Trial, error) {
	docs := req.Documents
	comparisons := []Comparison{{Question: req.Query, Relevant: req.Relevant}}
	if len(docs) == 0 {
		if req.Query != "" || len(req.Relevant) > 0 {
			return nil, errors.New("provide documents for a custom query")
		}
		docs = make([]string, len(examples))
		comparisons = make([]Comparison, len(examples))
		for i, ex := range examples {
			docs[i] = ex.passage
			comparisons[i] = Comparison{Question: ex.question, Relevant: []int{i}}
		}
	} else if len(docs) < 2 || len(docs) > 256 || strings.TrimSpace(req.Query) == "" || len(req.Query) > 4096 {
		return nil, errors.New("provide 2–256 documents and a query up to 4096 bytes")
	}
	if len(req.Relevant) > len(docs) {
		return nil, errors.New("too many judgments")
	}
	for _, id := range req.Relevant {
		if id < 0 || id >= len(docs) {
			return nil, errors.New("relevant document is outside the sample")
		}
	}
	if len(req.QueryPrefix)+len(req.DocumentPrefix) > 1024 {
		return nil, errors.New("prefixes must fit in 1024 bytes")
	}
	if info, ok := embedlocal.TextInfoFor(req.Model); ok && req.Model != "" {
		req.QueryPrefix, req.DocumentPrefix = info.QueryPrefix, info.DocumentPrefix
	}
	chunks := make([]string, 0, len(docs))
	owners := make([]int, 0, len(docs))
	for i, text := range docs {
		parts := vector.Split(text, vector.SplitOptions{MaxRunes: 1000, Overlap: 100})
		if len(parts) == 0 {
			return nil, fmt.Errorf("document %d is empty", i+1)
		}
		for _, part := range parts {
			chunks = append(chunks, req.DocumentPrefix+part.Text)
			owners = append(owners, i)
		}
		if len(chunks) > 1024 {
			return nil, errors.New("sample exceeds 1024 chunks, select fewer documents")
		}
	}
	if err := lexical(ctx, docs, comparisons); err != nil {
		return nil, err
	}
	return &Trial{req.Model, req.QueryPrefix, docs, chunks, owners, comparisons}, nil
}

func (t *Trial) Run(ctx context.Context, encode Encode) (Result, error) {
	comparisons := slices.Clone(t.comparisons)
	out := Result{Model: t.model, Documents: t.docs, Comparisons: comparisons, Chunks: len(t.chunks)}
	start := time.Now()
	warm, _, err := encode(ctx, []string{t.queryPrefix + comparisons[0].Question})
	if err != nil {
		return Result{}, err
	}
	out.LoadMS = millis(start)
	if len(warm) != 1 || len(warm[0]) == 0 {
		return Result{}, errors.New("model returned no warm-up vector")
	}
	out.Dimensions = len(warm[0])
	out.VectorBytes = int64(out.Dimensions) * 4 * int64(len(t.chunks))
	vectors := make([][]float32, 0, len(t.chunks))
	start = time.Now()
	for batch := range slices.Chunk(t.chunks, embedlocal.BatchItems) {
		vs, n, err := encode(ctx, batch)
		if err != nil {
			return Result{}, err
		}
		if len(vs) != len(batch) {
			return Result{}, errors.New("model returned an incomplete batch")
		}
		vectors = append(vectors, vs...)
		out.Tokens += n
	}
	out.IndexMS = millis(start)
	latencies := make([]float64, len(comparisons))
	scores := make([]float64, len(t.docs))
	for i := range comparisons {
		q := &comparisons[i]
		start = time.Now()
		vs, _, err := encode(ctx, []string{t.queryPrefix + q.Question})
		if err != nil {
			return Result{}, err
		}
		if len(vs) != 1 {
			return Result{}, errors.New("model returned no query vector")
		}
		latencies[i] = millis(start)
		order := make([]int, len(t.docs))
		for j := range order {
			order[j] = j
			scores[j] = math.Inf(-1)
		}
		for j, v := range vectors {
			if len(v) != len(vs[0]) || len(v) != out.Dimensions {
				return Result{}, errors.New("model dimensions changed during comparison")
			}
			var dot float64
			for k, x := range v {
				dot += float64(x) * float64(vs[0][k])
			}
			scores[t.owners[j]] = max(scores[t.owners[j]], dot)
		}
		slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(scores[b], scores[a]) })
		fused, err := rrf.Fuse(60, []rrf.Leg[int]{{Name: "keyword", Weight: 1, Keys: q.Keyword.Hits}, {Name: "vector", Weight: 1, Keys: order}})
		if err != nil {
			return Result{}, err
		}
		both := make([]int, min(rankLimit, len(fused)))
		for j := range both {
			both[j] = fused[j].Key
		}
		q.Keyword = rank(q.Keyword.Hits, q.Relevant)
		q.Vector = rank(order, q.Relevant)
		q.Hybrid = rank(both, q.Relevant)
	}
	slices.Sort(latencies)
	out.QueryMS = latencies[(len(latencies)-1)/2]
	return out, nil
}

func millis(start time.Time) float64 { return float64(time.Since(start)) / 1e6 }

const rankLimit = 10

func rank(ids, labels []int) Ranking {
	r := Ranking{Hits: ids[:min(rankLimit, len(ids))]}
	if len(labels) == 0 {
		return r
	}
	relevant := map[int]bool{}
	for _, id := range labels {
		relevant[id] = true
	}
	var gain, ideal float64
	for i := range min(rankLimit, len(relevant)) {
		ideal += 1 / math.Log2(float64(i+2))
	}
	for i, id := range r.Hits {
		if relevant[id] {
			gain += 1 / math.Log2(float64(i+2))
		}
	}
	score := gain / ideal
	r.NDCG = &score
	return r
}

// Use an isolated, transient FTS index. User input is a bag of terms, never
// an FTS expression. Rows without a match do not contribute to fusion.
func lexical(ctx context.Context, docs []string, comparisons []Comparison) error {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.ExecContext(ctx, "CREATE VIRTUAL TABLE sample USING fts5(body)"); err != nil {
		return err
	}
	for i, doc := range docs {
		if _, err = db.ExecContext(ctx, "INSERT INTO sample(rowid,body) VALUES (?,?)", i+1, doc); err != nil {
			return err
		}
	}
	for i := range comparisons {
		q := &comparisons[i]
		words := strings.FieldsFunc(q.Question, func(c rune) bool { return !unicode.IsLetter(c) && !unicode.IsDigit(c) })
		if len(words) == 0 {
			continue
		}
		if len(words) > 128 {
			return errors.New("query exceeds 128 words")
		}
		rows, err := db.QueryContext(ctx, `SELECT rowid-1 FROM sample WHERE sample MATCH ? ORDER BY rank,rowid`, `"`+strings.Join(words, `" OR "`)+`"`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			q.Keyword.Hits = append(q.Keyword.Hits, id)
		}
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}
