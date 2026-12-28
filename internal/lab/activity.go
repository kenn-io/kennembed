package lab

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shirou/gopsutil/v4/process"
	"go.kenn.io/kit/embedlocal"
	"go.opentelemetry.io/otel"
)

type Usage struct {
	Requests, Failed, Inputs, Tokens, Vectors int64
	VectorBytes                               int64
	LatencyMS                                 float64
}

type Hour struct {
	Start                 int64
	Clients               map[string]Usage
	CPUSeconds, GPUTimeMS float64
	PeakRSS, PeakVRAM     uint64
}
type Resources struct {
	RSS        uint64
	CPUSeconds float64
	GPUPercent *int
	VRAM       *uint64
}
type Activity struct {
	Now      Resources
	Hours    []Hour
	Warning  string
	Resident []Resident
}
type Resident struct {
	Model, Device string
	Dimensions    int
}

// Keep only aggregate measurements. No caller-provided model paths, request
// bodies, query strings, application names or vectors enter the database.
type History struct {
	metrics instruments
	mu      sync.Mutex
	db      *sql.DB
	hours   []Hour
	saved   int // Length of the persisted prefix. Only the last bucket can change.
	gpuTime atomic.Int64
	current Resources
	warning string
	process *process.Process
	cancel  context.CancelFunc
	done    chan struct{}
}

func Open(ctx context.Context, dir string) (*History, error) {
	path, err := filepath.Abs(filepath.Join(dir, "activity.sqlite"))
	if err != nil {
		return nil, err
	}
	name := filepath.ToSlash(path)
	if runtime.GOOS == "windows" {
		name = "/" + name
	}
	u := url.URL{Scheme: "file", Path: name}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	h := &History{metrics: newInstruments(otel.Meter(Scope)), db: db, done: make(chan struct{})}
	if err = h.restore(ctx); err != nil {
		// A corrupt or unwritable history must not prevent inference.
		db.Close()
		h.db = nil
		h.hours = nil
		h.warning = fmt.Sprintf("Activity is in memory only: %v", err)
	}
	h.saved = len(h.hours)
	h.process, _ = process.NewProcessWithContext(ctx, int32(os.Getpid()))
	h.current = h.sample(ctx)
	// Serve closes the monitor after draining requests. A final flush must
	// survive cancellation of the server's request context.
	run, cancel := context.WithCancel(context.WithoutCancel(ctx))
	h.cancel = cancel
	go h.loop(run)
	return h, nil
}

func (h *History) restore(ctx context.Context) error {
	if _, err := h.db.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS hours (start INTEGER PRIMARY KEY, data BLOB NOT NULL)"); err != nil {
		return err
	}
	rows, err := h.db.QueryContext(ctx, "SELECT data FROM hours WHERE start >= ? ORDER BY start", cutoff())
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var b []byte
		var hour Hour
		if err := rows.Scan(&b); err != nil {
			return err
		}
		if err := json.Unmarshal(b, &hour); err != nil {
			return err
		}
		if hour.Clients == nil {
			return errors.New("invalid activity bucket")
		}
		h.hours = append(h.hours, hour)
	}
	return rows.Err()
}

func cutoff() int64 { return time.Now().UTC().Truncate(time.Hour).Add(-719 * time.Hour).Unix() }
func (h *History) bucket() *Hour {
	now := time.Now().UTC().Truncate(time.Hour).Unix()
	n := len(h.hours)
	if n == 0 || h.hours[n-1].Start != now {
		h.hours = append(h.hours, Hour{Start: now, Clients: map[string]Usage{}})
	}
	h.saved = min(h.saved, len(h.hours)-1)
	return &h.hours[len(h.hours)-1]
}

func (h *History) Record(ctx context.Context, app, model string, u Usage) {
	switch app {
	case "agentsview", "docbank", "kata", "msgvault", "benchmark", "forge":
	default:
		app = "other"
	}
	title := "Other model"
	if info, ok := embedlocal.TextInfoFor(model); ok && model != "" {
		title = info.Title
	}
	if known := ModelTitle(model); known != "" {
		title = known
	}
	if model == embedlocal.FaceModel {
		title = "Faces"
	}
	h.metrics.record(ctx, app, title, u)
	key := app + " / " + title
	h.mu.Lock()
	defer h.mu.Unlock()
	b := h.bucket()
	v := b.Clients[key]
	v.Requests++
	v.Failed += u.Failed
	v.Inputs += u.Inputs
	v.Tokens += u.Tokens
	v.Vectors += u.Vectors
	v.VectorBytes += u.VectorBytes
	v.LatencyMS += u.LatencyMS
	b.Clients[key] = v
}

// GPUTime counts elapsed batch time once per native call, never once per
// waiting request. Parallel batches can sum to more than wall time.
func (h *History) GPUTime(d time.Duration) {
	// A native batch can outlive every request it serves.
	h.metrics.gpu.Add(context.Background(), d.Seconds())
	h.mu.Lock()
	defer h.mu.Unlock()
	h.gpuTime.Add(int64(d))
	h.bucket().GPUTimeMS += float64(d) / 1e6
}

func (h *History) sample(ctx context.Context) Resources {
	var r Resources
	if h.process != nil {
		if m, e := h.process.MemoryInfoWithContext(ctx); e == nil {
			r.RSS = m.RSS
		}
		if t, e := h.process.TimesWithContext(ctx); e == nil {
			r.CPUSeconds = t.User + t.System
		}
	}
	if runtime.GOOS == "linux" {
		// These DRM counters describe the whole device. Never attribute shared
		// memory to a process or guess which card when several are present.
		cards, _ := filepath.Glob("/sys/class/drm/card[0-9]*/device/gpu_busy_percent")
		if len(cards) == 1 {
			read := func(p string) (uint64, error) {
				b, e := os.ReadFile(p)
				if e != nil {
					return 0, e
				}
				// Device memory must fit the signed OpenTelemetry gauge.
				return strconv.ParseUint(strings.TrimSpace(string(b)), 10, 63)
			}
			if n, e := read(cards[0]); e == nil && n <= 100 {
				r.GPUPercent = new(int(n))
			}
			if n, e := read(filepath.Join(filepath.Dir(cards[0]), "mem_info_vram_used")); e == nil {
				r.VRAM = &n
			}
		}
	}
	return r
}

// Measure samples the entire process and device. Concurrent client traffic
// contributes to these deltas as well as to the hourly history.
func (h *History) Measure(ctx context.Context) func(*Result) {
	before := h.sample(ctx)
	gpu := h.gpuTime.Load()
	return func(r *Result) {
		after := h.sample(ctx)
		r.GPUTimeMS = float64(h.gpuTime.Load()-gpu) / 1e6
		r.CPUSeconds = max(0, after.CPUSeconds-before.CPUSeconds)
		r.RSS = after.RSS
		r.VRAM = after.VRAM
	}
}

func (h *History) tick(ctx context.Context) {
	now := h.sample(ctx)
	h.mu.Lock()
	defer h.mu.Unlock()
	delta := now.CPUSeconds - h.current.CPUSeconds
	h.current = now
	h.metrics.sample(ctx, now, delta)
	if delta <= 0 && h.saved == len(h.hours) {
		return
	}
	b := h.bucket()
	b.CPUSeconds += max(delta, 0)
	b.PeakRSS = max(now.RSS, b.PeakRSS)
	if now.VRAM != nil {
		b.PeakVRAM = max(b.PeakVRAM, *now.VRAM)
	}
}
func (h *History) loop(ctx context.Context) {
	defer close(h.done)
	sample := time.NewTicker(2 * time.Second)
	defer sample.Stop()
	save := time.NewTicker(time.Minute)
	defer save.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-sample.C:
			h.tick(ctx)
		case <-save.C:
			err := h.flush(ctx)
			if h.db == nil {
				continue
			}
			h.mu.Lock()
			h.warning = ""
			if err != nil {
				h.warning = fmt.Sprintf("Cannot save activity: %v", err)
			}
			h.mu.Unlock()
		}
	}
}

func (h *History) flush(ctx context.Context) error {
	h.mu.Lock()
	old := cutoff()
	for len(h.hours) > 0 && h.hours[0].Start < old {
		h.hours = h.hours[1:]
		h.saved = max(0, h.saved-1)
	}
	first := h.saved
	h.saved = len(h.hours)
	if h.db == nil {
		h.mu.Unlock()
		return nil
	}
	pending := cloneHours(h.hours[first:])
	h.mu.Unlock()
	for _, hour := range pending {
		raw, err := json.Marshal(hour)
		if err == nil {
			_, err = h.db.ExecContext(ctx, "INSERT OR REPLACE INTO hours VALUES(?,?)", hour.Start, raw)
		}
		if err != nil {
			h.mu.Lock()
			h.saved = first
			h.mu.Unlock()
			return err
		}
	}
	_, err := h.db.ExecContext(ctx, "DELETE FROM hours WHERE start < ?", old)
	return err
}
func (h *History) Close() error {
	h.cancel()
	<-h.done
	// Final samples and writes outlive cancellation of the caller.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h.tick(ctx)
	if h.db == nil {
		return nil
	}
	return errors.Join(h.flush(ctx), h.db.Close())
}

func cloneHours(hours []Hour) []Hour {
	out := make([]Hour, 0, len(hours))
	old := cutoff()
	for _, hour := range hours {
		if hour.Start >= old {
			hour.Clients = maps.Clone(hour.Clients)
			out = append(out, hour)
		}
	}
	return out
}

func (h *History) Snapshot() Activity {
	h.mu.Lock()
	defer h.mu.Unlock()
	return Activity{Now: h.current, Warning: h.warning, Hours: cloneHours(h.hours), Resident: []Resident{}}
}
