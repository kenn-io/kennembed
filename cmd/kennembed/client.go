package main

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/spf13/cobra"
	"go.kenn.io/kennembed/embedserver"
	"go.kenn.io/kennembed/internal/apps"
	"go.kenn.io/kennembed/internal/lab"
	"go.kenn.io/kit/embedlocal"
	"go.kenn.io/kit/embedlocal/embedassets"
	"go.kenn.io/kit/tui/termtext"
)

func clientCommand(cmd *cobra.Command, opts embedserver.Options, action string, serve func(context.Context, embedserver.Options) error) error {
	ctx := cmd.Context()
	endpoint, err := embedlocal.Endpoint(ctx, embedlocal.Options{DataDir: opts.DataDir, SkipOllama: true})
	if errors.Is(err, embedlocal.ErrNotFound) {
		if action == "web" {
			opts.ShowDashboardURL = true
			return serve(ctx, opts)
		}
		return errors.New("no local server found, start kennembed web first")
	}
	if err != nil {
		return err
	}
	base := strings.TrimSuffix(endpoint, "/v1")
	var body *lab.Request
	path := "/api/activity"
	switch action {
	case "web":
		if err := fetch(ctx, base+path, nil, new(lab.Activity)); err != nil {
			return err
		}
		fmt.Fprintln(cmd.OutOrStdout(), base+"/")
		return nil
	case "tui":
		m := terminal{ctx: ctx, base: base}
		if err := fetch(ctx, base+"/api/models", nil, &m.models); err != nil {
			return err
		}
		_, err := tea.NewProgram(m, tea.WithContext(ctx), tea.WithOutput(cmd.OutOrStdout())).Run()
		return err
	case "models":
		path = "/api/models"
	case "benchmark":
		path = "/api/benchmark"
		if opts.DefaultModel == "" {
			return errors.New("choose a model with --model")
		}
		in := lab.Request{}
		if live, _ := cmd.Flags().GetBool("agentsview"); live {
			in.Query, _ = cmd.Flags().GetString("query")
			if strings.TrimSpace(in.Query) == "" || len(in.Query) > 4096 {
				return errors.New("provide a nonempty --query up to 4096 bytes")
			}
			docs, err := apps.Sample(ctx, "agentsview")
			if err != nil {
				return err
			}
			for _, doc := range docs {
				in.Documents = append(in.Documents, doc.Text)
			}
		} else if file, _ := cmd.Flags().GetString("corpus"); file != "" {
			f, err := os.Open(file)
			if err != nil {
				return err
			}
			defer f.Close()
			if err := json.UnmarshalRead(io.LimitReader(f, (4<<20)+1), &in, json.RejectUnknownMembers(true)); err != nil {
				return err
			}
			if len(in.Documents) == 0 {
				return errors.New("corpus requires Documents")
			}
		}
		in.Model = opts.DefaultModel
		// The server can have a different working directory.
		if file, local, err := embedassets.LocalModelPath(in.Model); err != nil {
			return err
		} else if local {
			in.Model = file
		}
		in.Download, _ = cmd.Flags().GetBool("download")
		body = &in
	}
	var answer any
	if err := fetch(ctx, base+path, body, &answer); err != nil {
		return err
	}
	return json.MarshalWrite(cmd.OutOrStdout(), answer)
}

func fetch(ctx context.Context, url string, in *lab.Request, out any) error {
	method := http.MethodGet
	var body io.Reader
	timeout := 30 * time.Second
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
		method = http.MethodPost
		timeout = 31 * time.Minute
	}
	r, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return err
	}
	r.Header.Set("Content-Type", "application/json")
	c := http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Do(r)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == 404 {
		return errors.New("this server has no dashboard, start the standalone Kennembed version")
	}
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
		return fmt.Errorf("%s: %s", res.Status, strings.TrimSpace(string(b)))
	}
	return json.UnmarshalRead(res.Body, out)
}

type terminal struct {
	ctx      context.Context
	base     string
	models   []lab.ModelInfo
	current  int
	activity lab.Activity
	result   string
	failure  error
	busy     bool
}
type refreshed struct {
	a   lab.Activity
	err error
}
type completed string

func (m terminal) Init() tea.Cmd {
	return tea.Tick(0, m.refresh)
}

func (m terminal) refresh(time.Time) tea.Msg {
	var a lab.Activity
	err := fetch(m.ctx, m.base+"/api/activity", nil, &a)
	return refreshed{a, err}
}

func (m terminal) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case refreshed:
		m.activity = v.a
		m.failure = v.err
		return m, tea.Tick(2*time.Second, m.refresh)
	case completed:
		m.busy = false
		m.result = string(v)
	case tea.KeyPressMsg:
		switch v.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		case "up", "k":
			m.current = max(0, m.current-1)
		case "down", "j":
			m.current = min(len(m.models)-1, m.current+1)
		case "enter":
			if m.busy || len(m.models) == 0 {
				return m, nil
			}
			model := m.models[m.current]
			if !model.Cached {
				m.result = "Model missing. Download it in the web UI first."
				return m, nil
			}
			m.busy = true
			m.result = "Running Kit guide trial…"
			return m, func() tea.Msg {
				var out lab.Result
				if err := fetch(m.ctx, m.base+"/api/benchmark", &lab.Request{Model: model.Name, QueryPrefix: model.QueryPrefix, DocumentPrefix: model.DocumentPrefix}, &out); err != nil {
					return completed(err.Error())
				}
				var score float64
				for _, q := range out.Comparisons {
					if q.Vector.NDCG != nil {
						score += *q.Vector.NDCG
					}
				}
				return completed(fmt.Sprintf("%s   vector nDCG@10 %.3f   %.1f chunks/s   query %.1f ms", model.Title, score/float64(len(out.Comparisons)), 1000*float64(out.Chunks)/out.IndexMS, out.QueryMS))
			}
		}
	}
	return m, nil
}

func (m terminal) View() tea.View {
	var b strings.Builder
	fmt.Fprintf(&b, "Kennembed    %s\n\n", m.base)
	if m.failure != nil {
		fmt.Fprintln(&b, termtext.SanitizeLine(m.failure.Error()))
	}
	now := m.activity.Now
	fmt.Fprintf(&b, "RAM %.0f MiB    CPU %.2f s", float64(now.RSS)/(1<<20), now.CPUSeconds)
	if now.GPUPercent != nil {
		fmt.Fprintf(&b, "    Device %d%%", *now.GPUPercent)
	}
	if now.VRAM != nil {
		fmt.Fprintf(&b, "    VRAM %.0f MiB", float64(*now.VRAM)/(1<<20))
	}
	fmt.Fprintln(&b)
	for _, r := range m.activity.Resident {
		fmt.Fprintf(&b, "%s  %d dims\n%s\n", termtext.SanitizeLine(filepath.Base(r.Model)), r.Dimensions, termtext.SanitizeLine(r.Device))
	}
	var n, tokens, fail int64
	since := time.Now().Truncate(time.Hour).Add(-23 * time.Hour).Unix()
	for _, h := range m.activity.Hours {
		if h.Start >= since {
			for _, v := range h.Clients {
				n += v.Vectors
				tokens += v.Tokens
				fail += v.Failed
			}
		}
	}
	fmt.Fprintf(&b, "\nLast 24 hourly buckets    %d vectors    %d tokens    %d failed\n\n", n, tokens, fail)
	for i, v := range m.models {
		cursor := " "
		if i == m.current {
			cursor = ">"
		}
		state := "missing"
		if v.Cached {
			state = "ready"
		}
		fmt.Fprintf(&b, "%s %-25s %5d dims %7.0f MB  %s\n", cursor, termtext.SanitizeLine(v.Title), v.Dimensions, float64(v.DownloadBytes)/1e6, state)
	}
	fmt.Fprintf(&b, "\n%s\n\n↑/↓ select   enter run trial   q quit", termtext.SanitizeLine(m.result))
	view := tea.NewView(b.String())
	view.AltScreen = true
	return view
}
