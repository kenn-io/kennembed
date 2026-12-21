package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/spf13/cobra"
	"go.kenn.io/kennembed/embedserver"
	"go.kenn.io/kennembed/internal/lab"
	"go.kenn.io/kit/embedlocal"
)

type modelRow struct {
	Title, Name   string
	Dimensions    int
	DownloadBytes int64
	Cached        bool
}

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
	if action == "web" {
		var activity lab.Activity
		if err := fetch(ctx, base+"/api/activity", &activity); err != nil {
			return err
		}
		fmt.Fprintln(cmd.OutOrStdout(), base+"/")
		return nil
	}
	if action == "tui" {
		var models []modelRow
		if err := fetch(ctx, base+"/api/models", &models); err != nil {
			return err
		}
		_, err := tea.NewProgram(terminal{ctx: ctx, base: base, models: models}, tea.WithContext(ctx), tea.WithOutput(cmd.OutOrStdout())).Run()
		return err
	}
	path := "/api/activity"
	if action == "models" {
		path = "/api/models"
	}
	var answer any
	if err := fetch(ctx, base+path, &answer); err != nil {
		return err
	}
	return json.MarshalWrite(cmd.OutOrStdout(), answer)
}

func fetch(ctx context.Context, url string, out any) error {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	c := http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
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
	models   []modelRow
	activity lab.Activity
	failure  error
}
type refreshed struct {
	a   lab.Activity
	err error
}
type refresh struct{}

func (m terminal) Init() tea.Cmd {
	return func() tea.Msg {
		var a lab.Activity
		err := fetch(m.ctx, m.base+"/api/activity", &a)
		return refreshed{a, err}
	}
}
func (m terminal) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case refresh:
		return m, m.Init()
	case refreshed:
		m.activity = v.a
		m.failure = v.err
		return m, tea.Tick(2*time.Second, func(time.Time) tea.Msg { return refresh{} })
	case tea.KeyPressMsg:
		if k := v.String(); k == "q" || k == "ctrl+c" {
			return m, tea.Quit
		}
	}
	return m, nil
}

func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}
func (m terminal) View() tea.View {
	var b strings.Builder
	fmt.Fprintf(&b, "Kennembed    %s\n\n", m.base)
	if m.failure != nil {
		fmt.Fprintln(&b, plain(m.failure.Error()))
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
		fmt.Fprintf(&b, "%s  %d dims\n%s\n", plain(filepath.Base(r.Model)), r.Dimensions, plain(r.Device))
	}
	var n, tokens, fail int64
	for _, h := range m.activity.Hours {
		if h.Start >= time.Now().Truncate(time.Hour).Add(-23*time.Hour).Unix() {
			for _, v := range h.Clients {
				n += v.Vectors
				tokens += v.Tokens
				fail += v.Failed
			}
		}
	}
	fmt.Fprintf(&b, "\nLast 24 hourly buckets    %d vectors    %d tokens    %d failed\n\n", n, tokens, fail)
	for _, v := range m.models {
		state := "missing"
		if v.Cached {
			state = "ready"
		}
		fmt.Fprintf(&b, "%-25s %5d dims %7.0f MB  %s\n", plain(v.Title), v.Dimensions, float64(v.DownloadBytes)/1e6, state)
	}
	fmt.Fprintf(&b, "\nCompare models at %s   q quit", m.base)
	view := tea.NewView(b.String())
	view.AltScreen = true
	return view
}
